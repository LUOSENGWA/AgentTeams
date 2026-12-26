package task

import (
	"encoding/json"
	"sort"
)

// templateDiff is the structural diff between two template definitions.
// Nodes are keyed by node_key, edges by (from, to). Changed entries carry
// the full from/to node or edge objects so callers can render them.
type templateDiff struct {
	NodesAdded   []templateNode        `json:"nodes_added"`
	NodesRemoved []templateNode        `json:"nodes_removed"`
	NodesChanged []templateNodeChange  `json:"nodes_changed"`
	EdgesAdded   []templateEdge        `json:"edges_added"`
	EdgesRemoved []templateEdge        `json:"edges_removed"`
	EdgesChanged []templateEdgeChange  `json:"edges_changed"`
}

type templateNodeChange struct {
	NodeKey string        `json:"node_key"`
	From    templateNode  `json:"from"`
	To      templateNode  `json:"to"`
}

type templateEdgeChange struct {
	From string       `json:"from"`
	To   string       `json:"to"`
}

// diffTemplateGraphs computes the structural diff from -> to. Empty slices
// are normalized to non-nil so JSON renders [] instead of null.
func diffTemplateGraphs(from, to *templateGraph) templateDiff {
	d := templateDiff{
		NodesAdded:   []templateNode{},
		NodesRemoved: []templateNode{},
		NodesChanged: []templateNodeChange{},
		EdgesAdded:   []templateEdge{},
		EdgesRemoved: []templateEdge{},
		EdgesChanged: []templateEdgeChange{},
	}
	fromNodes := map[string]templateNode{}
	for _, n := range from.Nodes {
		fromNodes[n.NodeKey] = n
	}
	toNodes := map[string]templateNode{}
	for _, n := range to.Nodes {
		toNodes[n.NodeKey] = n
	}
	for key, n := range toNodes {
		if _, ok := fromNodes[key]; !ok {
			d.NodesAdded = append(d.NodesAdded, n)
		}
	}
	for key, n := range fromNodes {
		if _, ok := toNodes[key]; !ok {
			d.NodesRemoved = append(d.NodesRemoved, n)
		} else if !jsonNodesEqual(n, toNodes[key]) {
			d.NodesChanged = append(d.NodesChanged, templateNodeChange{NodeKey: key, From: n, To: toNodes[key]})
		}
	}
	edgeKey := func(e templateEdge) string { return e.From + "\x00" + e.To }
	fromEdges := map[string]templateEdge{}
	for _, e := range from.Edges {
		fromEdges[edgeKey(e)] = e
	}
	toEdges := map[string]templateEdge{}
	for _, e := range to.Edges {
		toEdges[edgeKey(e)] = e
	}
	for key, e := range toEdges {
		if _, ok := fromEdges[key]; !ok {
			d.EdgesAdded = append(d.EdgesAdded, e)
		}
	}
	for key, e := range fromEdges {
		if _, ok := toEdges[key]; !ok {
			d.EdgesRemoved = append(d.EdgesRemoved, e)
		}
	}
	sort.Slice(d.NodesAdded, func(i, j int) bool { return d.NodesAdded[i].NodeKey < d.NodesAdded[j].NodeKey })
	sort.Slice(d.NodesRemoved, func(i, j int) bool { return d.NodesRemoved[i].NodeKey < d.NodesRemoved[j].NodeKey })
	sort.Slice(d.NodesChanged, func(i, j int) bool { return d.NodesChanged[i].NodeKey < d.NodesChanged[j].NodeKey })
	sort.Slice(d.EdgesAdded, func(i, j int) bool { return edgeKey(d.EdgesAdded[i]) < edgeKey(d.EdgesAdded[j]) })
	sort.Slice(d.EdgesRemoved, func(i, j int) bool { return edgeKey(d.EdgesRemoved[i]) < edgeKey(d.EdgesRemoved[j]) })
	return d
}

// jsonNodesEqual compares two nodes by their canonical JSON encoding
// (templateNode carries a json.RawMessage Config, which is not
// directly comparable).
func jsonNodesEqual(a, b templateNode) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(ab) == string(bb)
}
