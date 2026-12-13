// Copyright 2026 Paralux AI, Inc.
// SPDX-License-Identifier: Apache-2.0

// Package reader extracts a bounded sequence-flow graph from a subset of BPMN 2.0 XML.
package reader

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const (
	model       = "http://www.omg.org/spec/BPMN/20100524/MODEL"
	bpmndi      = "http://www.omg.org/spec/BPMN/20100524/DI"
	dc          = "http://www.omg.org/spec/DD/20100524/DC"
	di          = "http://www.omg.org/spec/DD/20100524/DI"
	maxBytes    = 8 << 20
	maxTokens   = 20000
	maxAttrs    = 20000
	maxElements = 1000
	maxDepth    = 48
)

// Process holds one process in XML source order. ID is empty if omitted.
type Process struct {
	ID    string
	Nodes []Node
	Flows []Flow
}

// Node.Kind is the element's local name. [Start, End) covers the complete
// element in the original file, in bytes starting at zero.
type Node struct {
	ID, Kind   string
	Start, End int64
}

// Flow connects node IDs. ID is optional. Offsets follow the Node convention.
type Flow struct {
	ID, Source, Target string
	Start, End         int64
}

var idPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,255}$`)

// RawToken returns the XML declaration as an opaque instruction. Only XML
// 1.0 with UTF-8 input is supported.
var declaration = regexp.MustCompile(`^[ \t\r\n]*version\s*=\s*("1\.0"|'1\.0')` +
	`(\s+encoding\s*=\s*(?i:"UTF-8"|'UTF-8'))?` +
	`(\s+standalone\s*=\s*("(yes|no)"|'(yes|no)'))?\s*$`)

// encoding/xml accepts adjacent attributes without the required whitespace.
// Check separators on a start tag whose quotes the decoder has already paired.
func separated(tag []byte) bool {
	for i := 0; i < len(tag); i++ {
		if tag[i] != '\'' && tag[i] != '"' {
			continue
		}
		end := bytes.IndexByte(tag[i+1:], tag[i])
		if end < 0 {
			return false
		}
		i += end + 1
		if i+1 >= len(tag) || !strings.ContainsRune(" \t\r\n/>", rune(tag[i+1])) {
			return false
		}
	}
	return true
}

type parser struct {
	process      Process
	ids          map[string]bool
	nodes        map[string]string
	flows        map[string]int
	refs         []reference
	starts       int
	foundProcess bool
}

type reference struct {
	node, flow string
	incoming   bool
	offset     int64
}

type frame struct {
	raw    xml.Name
	ns     map[string]string
	kind   string
	id     string
	start  int64
	layout bool
	text   []byte
}

// Read accepts one definitions document containing one process. It returns
// no graph if a control-flow element is unsupported or a reference is invalid.
// It never evaluates expressions, runs scripts, or loads external resources.
func Read(r io.Reader) (*Process, error) {
	input, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, errors.New("cannot read XML input")
	}
	if len(input) > maxBytes {
		return nil, errors.New("XML exceeds 8 MiB")
	}
	body := bytes.TrimPrefix(input, []byte("\xef\xbb\xbf"))
	base := int64(len(input) - len(body))
	d := xml.NewDecoder(bytes.NewReader(body))
	p := parser{ids: make(map[string]bool), nodes: make(map[string]string), flows: make(map[string]int)}
	var stack []*frame
	elements, attrs := 0, 0
	for count := 0; ; count++ {
		at := base + d.InputOffset()
		// RawToken keeps the prefix, so an unbound prefix cannot masquerade
		// as a namespace. Check exact opening/closing names ourselves.
		token, err := d.RawToken()
		if err == io.EOF {
			if len(stack) != 0 || !p.foundProcess {
				return nil, fmt.Errorf("byte %d: expected a complete definitions document with one process", at)
			}
			if err := p.validate(); err != nil {
				return nil, err
			}
			return &p.process, nil
		}
		if err != nil {
			return nil, fmt.Errorf("byte %d: malformed XML", at)
		}
		if count >= maxTokens {
			return nil, fmt.Errorf("byte %d: XML exceeds %d tokens", at, maxTokens)
		}
		var parent *frame
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		switch t := token.(type) {
		case xml.StartElement:
			if parent == nil && elements > 0 {
				return nil, fmt.Errorf("byte %d: multiple XML roots", at)
			}
			if len(t.Attr) > 1 && !separated(input[at:base+d.InputOffset()]) {
				return nil, fmt.Errorf("byte %d: malformed XML attributes", at)
			}
			attrs += len(t.Attr)
			if attrs > maxAttrs {
				return nil, fmt.Errorf("byte %d: XML exceeds %d attributes", at, maxAttrs)
			}
			elements++
			if elements > maxElements || len(stack) >= maxDepth {
				return nil, fmt.Errorf("byte %d: XML element count or depth exceeded", at)
			}
			f, err := p.open(parent, t, at)
			if err != nil {
				return nil, fmt.Errorf("byte %d: %w", at, err)
			}
			stack = append(stack, f)
		case xml.EndElement:
			if parent == nil || t.Name != parent.raw {
				return nil, fmt.Errorf("byte %d: mismatched closing tag", at)
			}
			stack = stack[:len(stack)-1]
			end := base + d.InputOffset()
			switch parent.kind {
			case "incoming", "outgoing":
				id := strings.Trim(string(parent.text), " \r\n\t")
				p.refs = append(p.refs, reference{stack[len(stack)-1].id, id, parent.kind == "incoming", parent.start})
			case "sequenceFlow":
				p.process.Flows[len(p.process.Flows)-1].End = end
			default:
				if _, node := p.nodes[parent.id]; node {
					p.process.Nodes[len(p.process.Nodes)-1].End = end
				}
			}
		case xml.CharData:
			if parent != nil {
				switch parent.kind {
				case "incoming", "outgoing":
					if len(parent.text)+len(t) > 1024 {
						return nil, fmt.Errorf("byte %d: flow reference too long", at)
					}
					parent.text = append(parent.text, t...)
					continue
				case "documentation", "script", "conditionExpression":
					continue
				}
			}
			if parent == nil {
				// Outside the root only literal XML whitespace is character data.
				t = input[at : base+d.InputOffset()]
			}
			if len(bytes.Trim(t, " \r\n\t")) > 0 {
				return nil, fmt.Errorf("byte %d: unexpected text", at)
			}
		case xml.Directive:
			return nil, fmt.Errorf("byte %d: XML directives and DTDs are unsupported", at)
		case xml.ProcInst:
			if t.Target != "xml" || at != base || !declaration.Match(t.Inst) {
				return nil, fmt.Errorf("byte %d: unsupported processing instruction", at)
			}
		}
	}
}

func (p *parser) open(parent *frame, t xml.StartElement, at int64) (*frame, error) {
	var ns map[string]string
	var container string
	if parent != nil {
		ns, container = parent.ns, parent.kind
	}
	ns, name, a, err := expand(ns, t)
	if err != nil {
		return nil, err
	}
	id, hasID := a["id"]
	if hasID {
		if !idPattern.MatchString(id) {
			return nil, errors.New("invalid or oversized ID")
		}
		if p.ids[id] {
			return nil, errors.New("duplicate ID")
		}
		p.ids[id] = true
	}
	f := &frame{raw: t.Name, ns: ns, kind: name.Local, id: id, start: at}
	diagram := container == "definitions" && name.Space == bpmndi && name.Local == "BPMNDiagram"
	if diagram || (parent != nil && parent.layout) {
		// Layout may carry IDs but must never conceal a model element.
		switch name.Space {
		case bpmndi, dc, di:
			f.layout = true
			f.kind = "layout"
			return f, nil
		default:
			return nil, errors.New("unsupported element in diagram layout")
		}
	}
	if name.Space != model {
		return nil, errors.New("unsupported element namespace, expected BPMN 2.0 MODEL")
	}
	if parent == nil && name.Local != "definitions" {
		return nil, errors.New("expected definitions root")
	}
	nodeParent := parent != nil && p.nodes[parent.id] != ""
	switch name.Local {
	case "definitions":
		if parent == nil {
			return f, nil
		}
	case "process":
		if container == "definitions" {
			if p.foundProcess {
				return nil, errors.New("multiple processes")
			}
			p.foundProcess = true
			p.process.ID = id
			return f, nil
		}
	case "startEvent", "endEvent", "exclusiveGateway", "userTask", "manualTask", "serviceTask", "sendTask", "scriptTask", "businessRuleTask":
		if container == "process" {
			if !hasID {
				return nil, errors.New("missing node ID")
			}
			if v, ok := a["isForCompensation"]; ok && v != "false" && v != "0" {
				return nil, errors.New("unsupported compensation activity")
			}
			p.nodes[id] = name.Local
			p.process.Nodes = append(p.process.Nodes, Node{ID: id, Kind: name.Local, Start: at})
			if name.Local == "startEvent" {
				p.starts++
			}
			if ref, ok := a["default"]; ok {
				p.refs = append(p.refs, reference{id, ref, false, at})
			}
			return f, nil
		}
	case "sequenceFlow":
		if container == "process" {
			if hasID {
				p.flows[id] = len(p.process.Flows)
			}
			p.process.Flows = append(p.process.Flows, Flow{ID: id, Source: a["sourceRef"], Target: a["targetRef"], Start: at})
			return f, nil
		}
	case "documentation":
		if nodeParent || container == "definitions" || container == "process" || container == "sequenceFlow" {
			return f, nil
		}
	case "incoming", "outgoing":
		if nodeParent {
			return f, nil
		}
	case "script":
		if container == "scriptTask" {
			return f, nil
		}
	case "conditionExpression":
		if container == "sequenceFlow" {
			return f, nil
		}
	}
	if len(name.Local) <= 64 && idPattern.MatchString(name.Local) {
		return nil, fmt.Errorf("unsupported element %s", name.Local)
	}
	return nil, errors.New("unsupported element")
}

func (p *parser) validate() error {
	if p.starts == 0 {
		return errors.New("missing start event")
	}
	for _, flow := range p.process.Flows {
		from, to := p.nodes[flow.Source], p.nodes[flow.Target]
		if from == "" || to == "" {
			return fmt.Errorf("byte %d: dangling sequence flow reference", flow.Start)
		}
		if from == "endEvent" || to == "startEvent" {
			return fmt.Errorf("byte %d: flow leaves an end event or enters a start event", flow.Start)
		}
	}
	for _, ref := range p.refs {
		idx, ok := p.flows[ref.flow]
		if !ok {
			return fmt.Errorf("byte %d: unknown flow reference", ref.offset)
		}
		flow := p.process.Flows[idx]
		if ref.incoming && ref.node != flow.Target || !ref.incoming && ref.node != flow.Source {
			return fmt.Errorf("byte %d: inconsistent flow reference", ref.offset)
		}
	}
	return nil
}
