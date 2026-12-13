// Copyright 2026 Paralux AI, Inc.
// SPDX-License-Identifier: Apache-2.0

package main

import "github.com/paralux-ai/bpmn-gates/reader"

type finding struct {
	Task        string   `json:"task"`
	Kind        string   `json:"kind"`
	Status      string   `json:"status"`
	Start       int64    `json:"start"`
	End         int64    `json:"end"`
	CanReachEnd bool     `json:"can_reach_end"`
	Path        []string `json:"path,omitempty"`
}

type edges map[string][]string

// A multi-source BFS discovers the nearest start. Parent links double as
// the visited set, so cycles and reconverging branches need no special case.
func walk(roots []string, adj edges, stop map[string]bool) map[string]string {
	parent := make(map[string]string)
	queue := append([]string(nil), roots...)
	for _, id := range roots {
		parent[id] = ""
	}
	for i := 0; i < len(queue); i++ {
		from := queue[i]
		for _, to := range adj[from] {
			if _, seen := parent[to]; seen || stop[to] {
				continue
			}
			parent[to] = from
			queue = append(queue, to)
		}
	}
	return parent
}

func analyze(p *reader.Process) []finding {
	forward, backward := edges{}, edges{}
	var starts, ends []string
	human := make(map[string]bool)
	for _, n := range p.Nodes {
		switch n.Kind {
		case "startEvent":
			starts = append(starts, n.ID)
		case "endEvent":
			ends = append(ends, n.ID)
		case "manualTask", "userTask":
			human[n.ID] = true
		}
	}
	for _, f := range p.Flows {
		forward[f.Source] = append(forward[f.Source], f.Target)
		backward[f.Target] = append(backward[f.Target], f.Source)
	}
	// A node missing from the second walk is gated only if the first
	// walk reached it. An isolated automated task is never proof of a gate.
	all := walk(starts, forward, nil)
	bypass := walk(starts, forward, human)
	toEnd := walk(ends, backward, nil)
	rows := make([]finding, 0)
	for _, n := range p.Nodes {
		switch n.Kind {
		case "serviceTask", "sendTask", "scriptTask", "businessRuleTask":
		default:
			continue
		}
		_, terminates := toEnd[n.ID]
		f := finding{Task: n.ID, Kind: n.Kind, Start: n.Start, End: n.End, CanReachEnd: terminates, Status: "gated"}
		if _, ok := all[n.ID]; !ok {
			f.Status = "unreachable"
		} else if _, ok := bypass[n.ID]; ok {
			f.Status = "ungated"
			for id := n.ID; id != ""; id = bypass[id] {
				f.Path = append(f.Path, id)
			}
			for i, j := 0, len(f.Path)-1; i < j; i, j = i+1, j-1 {
				f.Path[i], f.Path[j] = f.Path[j], f.Path[i]
			}
		}
		rows = append(rows, f)
	}
	return rows
}
