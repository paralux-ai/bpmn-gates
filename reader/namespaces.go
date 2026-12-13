// Copyright 2026 Paralux AI, Inc.
// SPDX-License-Identifier: Apache-2.0

package reader

import (
	"encoding/xml"
	"errors"
	"maps"
	"strings"
)

const (
	maxNamespaces     = 128
	maxNamespaceBytes = 2048
	xmlNS             = "http://www.w3.org/XML/1998/namespace"
	xmlnsNS           = "http://www.w3.org/2000/xmlns/"
	xsi               = "http://www.w3.org/2001/XMLSchema-instance"
)

func resolve(ns map[string]string, raw xml.Name, element bool) (xml.Name, error) {
	if strings.Contains(raw.Local, ":") || strings.Contains(raw.Space, ":") {
		return xml.Name{}, errors.New("invalid XML name")
	}
	if raw.Space == "" && !element {
		return raw, nil
	}
	if raw.Space == "xml" {
		return xml.Name{Space: xmlNS, Local: raw.Local}, nil
	}
	uri, ok := ns[raw.Space]
	if !ok && raw.Space != "" {
		return xml.Name{}, errors.New("undeclared namespace prefix")
	}
	return xml.Name{Space: uri, Local: raw.Local}, nil
}

// Apply all declarations before resolving any names, regardless of their
// order in the tag. The default namespace applies only to elements.
func expand(parent map[string]string, t xml.StartElement) (map[string]string, xml.Name, map[string]string, error) {
	ns := parent
	if ns == nil {
		ns = make(map[string]string)
	}
	declared := map[string]bool{}
	for _, a := range t.Attr {
		var prefix string
		switch {
		case a.Name.Space == "xmlns":
			prefix = a.Name.Local
		case a.Name.Space == "" && a.Name.Local == "xmlns":
		default:
			continue
		}
		if len(a.Value) > maxNamespaceBytes {
			return nil, xml.Name{}, nil, errors.New("namespace URI exceeds 2048 bytes")
		}
		if declared[prefix] || prefix == "xmlns" || (prefix != "" && a.Value == "") ||
			(prefix == "xml") != (a.Value == xmlNS) || a.Value == xmlnsNS || strings.ContainsAny(a.Value, " \t\r\n") {
			return nil, xml.Name{}, nil, errors.New("invalid or duplicate namespace declaration")
		}
		if len(declared) == 0 {
			ns = maps.Clone(ns)
		}
		declared[prefix] = true
		ns[prefix] = a.Value
		if len(ns) > maxNamespaces {
			return nil, xml.Name{}, nil, errors.New("more than 128 namespace bindings in scope")
		}
	}
	name, err := resolve(ns, t.Name, true)
	if err != nil {
		return nil, xml.Name{}, nil, err
	}
	attrs := map[string]string{}
	seen := map[xml.Name]bool{}
	for _, a := range t.Attr {
		if a.Name.Space == "xmlns" || a.Name == (xml.Name{Local: "xmlns"}) {
			continue
		}
		key, err := resolve(ns, a.Name, false)
		if err != nil {
			return nil, xml.Name{}, nil, err
		}
		if seen[key] {
			return nil, xml.Name{}, nil, errors.New("duplicate expanded attribute")
		}
		seen[key] = true
		switch {
		case key.Space == "":
			attrs[key.Local] = a.Value
		case key.Space == xsi && key.Local == "type" && name.Space == model:
			// A type override can change the meaning of a model element.
			// Permit the ordinary, opaque formal expression on a flow.
			prefix, local, ok := strings.Cut(a.Value, ":")
			if name.Local != "conditionExpression" ||
				!(a.Value == "tFormalExpression" || ok && prefix != "" && local == "tFormalExpression" && ns[prefix] == model) {
				return nil, xml.Name{}, nil, errors.New("unsupported model type override")
			}
		case key.Space == xsi && key.Local == "nil" && a.Value != "false" && a.Value != "0":
			return nil, xml.Name{}, nil, errors.New("unsupported nil element")
		}
	}
	// Only unqualified attributes identify graph elements and endpoints.
	for key := range seen {
		if key.Space != "" {
			switch key.Local {
			case "id", "sourceRef", "targetRef", "default", "isForCompensation":
				return nil, xml.Name{}, nil, errors.New("unexpected namespace on model attribute")
			}
		}
	}
	return ns, name, attrs, nil
}
