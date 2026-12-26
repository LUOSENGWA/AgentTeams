package task

import (
	"encoding/json"
	"testing"
)

func TestDiffTemplateGraphs(t *testing.T) {
	from := &templateGraph{
		Nodes: []templateNode{
			{NodeKey: "a", Title: "A", Kind: "task"},
			{NodeKey: "b", Title: "B", Kind: "task"},
			{NodeKey: "c", Title: "C old", Kind: "task"},
		},
		Edges: []templateEdge{{From: "a", To: "b"}, {From: "b", To: "c"}},
	}
	to := &templateGraph{
		Nodes: []templateNode{
			{NodeKey: "a", Title: "A", Kind: "task"},
			{NodeKey: "c", Title: "C new", Kind: "task"},
			{NodeKey: "d", Title: "D", Kind: "task"},
		},
		Edges: []templateEdge{{From: "a", To: "c"}},
	}
	d := diffTemplateGraphs(from, to)
	if len(d.NodesAdded) != 1 || d.NodesAdded[0].NodeKey != "d" {
		t.Fatalf("added = %+v", d.NodesAdded)
	}
	if len(d.NodesRemoved) != 1 || d.NodesRemoved[0].NodeKey != "b" {
		t.Fatalf("removed = %+v", d.NodesRemoved)
	}
	if len(d.NodesChanged) != 1 || d.NodesChanged[0].NodeKey != "c" || d.NodesChanged[0].From.Title != "C old" || d.NodesChanged[0].To.Title != "C new" {
		t.Fatalf("changed = %+v", d.NodesChanged)
	}
	if len(d.EdgesAdded) != 1 || d.EdgesAdded[0].From != "a" || d.EdgesAdded[0].To != "c" {
		t.Fatalf("edges added = %+v", d.EdgesAdded)
	}
	if len(d.EdgesRemoved) != 2 {
		t.Fatalf("edges removed = %+v", d.EdgesRemoved)
	}
	if len(d.EdgesChanged) != 0 {
		t.Fatalf("edges changed = %+v", d.EdgesChanged)
	}
	// Identical graphs: all slices empty (non-nil).
	same := diffTemplateGraphs(from, from)
	raw, _ := json.Marshal(same)
	for _, key := range []string{`"nodes_added":[]`, `"nodes_removed":[]`, `"nodes_changed":[]`, `"edges_added":[]`, `"edges_removed":[]`, `"edges_changed":[]`} {
		if !contains(raw, key) {
			t.Fatalf("identical diff should render empty arrays, got %s", raw)
		}
	}
}

func contains(b []byte, sub string) bool {
	return len(b) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(b); i++ {
			if string(b[i:i+len(sub)]) == sub {
				return true
			}
		}
		return false
	})()
}
