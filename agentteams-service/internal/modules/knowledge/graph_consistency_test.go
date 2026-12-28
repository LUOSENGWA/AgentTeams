package knowledge

import (
	"strings"
	"testing"
)

func existsFrom(paths ...string) func(string) bool {
	set := make(map[string]bool, len(paths))
	for _, p := range paths {
		set[p] = true
	}
	return func(rel string) bool { return set[rel] }
}

func TestValidateGraphSnapshotConsistencyClean(t *testing.T) {
	snapshot := &GraphSnapshot{
		Version: 1,
		Nodes: []GraphSnapshotNode{
			{ID: "virtual:digest", Path: "virtual:digest", Virtual: true},
			{ID: "memory/2026-11-19.md", Path: "memory/2026-11-19.md", Indexed: true},
			{ID: "digest/weekly.md", Path: "digest/weekly.md", Indexed: true},
		},
		Edges: []GraphSnapshotEdge{
			{Source: "virtual:digest", Target: "digest/weekly.md"},
			{Source: "digest/weekly.md", Target: "memory/2026-11-19.md"},
		},
	}
	issues := ValidateGraphSnapshotConsistency(snapshot, existsFrom("memory/2026-11-19.md", "digest/weekly.md"))
	if len(issues) != 0 {
		t.Fatalf("expected consistent snapshot, got %v", issues)
	}
}

func TestValidateGraphSnapshotConsistencyNilProbeSkipsExistenceOnly(t *testing.T) {
	snapshot := &GraphSnapshot{
		Version: 1,
		Nodes:   []GraphSnapshotNode{{ID: "memory/gone.md", Path: "memory/gone.md"}},
	}
	if issues := ValidateGraphSnapshotConsistency(snapshot, nil); len(issues) != 0 {
		t.Fatalf("nil probe should skip existence check, got %v", issues)
	}
	if issues := ValidateGraphSnapshotConsistency(snapshot, existsFrom()); len(issues) != 1 ||
		issues[0].Kind != GraphIssueMissingFile {
		t.Fatalf("expected one missing-file issue, got %v", issues)
	}
}

func TestValidateGraphSnapshotConsistencyShapeViolations(t *testing.T) {
	cases := []struct {
		name     string
		snapshot *GraphSnapshot
		exists   func(string) bool
		wantKind GraphConsistencyIssueKind
	}{
		{
			name:     "nil snapshot",
			snapshot: nil,
			wantKind: GraphIssueUnsupportedVersion,
		},
		{
			name: "bad version",
			snapshot: &GraphSnapshot{Version: 2, Nodes: []GraphSnapshotNode{
				{ID: "memory/a.md", Path: "memory/a.md"},
			}},
			exists:   existsFrom("memory/a.md"),
			wantKind: GraphIssueUnsupportedVersion,
		},
		{
			name: "missing identity",
			snapshot: &GraphSnapshot{Version: 1, Nodes: []GraphSnapshotNode{
				{Name: "no id, no path"},
			}},
			wantKind: GraphIssueMissingIdentity,
		},
		{
			name: "duplicate id",
			snapshot: &GraphSnapshot{Version: 1, Nodes: []GraphSnapshotNode{
				{ID: "dup", Path: "memory/a.md"},
				{ID: "dup", Path: "memory/b.md"},
			}},
			exists:   existsFrom("memory/a.md", "memory/b.md"),
			wantKind: GraphIssueDuplicateNode,
		},
		{
			name: "duplicate path",
			snapshot: &GraphSnapshot{Version: 1, Nodes: []GraphSnapshotNode{
				{ID: "one", Path: "memory/a.md"},
				{ID: "two", Path: "memory/a.md"},
			}},
			exists:   existsFrom("memory/a.md"),
			wantKind: GraphIssueDuplicateNode,
		},
		{
			name: "path outside scope",
			snapshot: &GraphSnapshot{Version: 1, Nodes: []GraphSnapshotNode{
				{ID: "x", Path: "session/secret.md"},
			}},
			exists:   existsFrom("session/secret.md"),
			wantKind: GraphIssuePathOutsideScope,
		},
		{
			name: "virtual claims indexed",
			snapshot: &GraphSnapshot{Version: 1, Nodes: []GraphSnapshotNode{
				{ID: "virtual:digest", Virtual: true, Indexed: true},
			}},
			wantKind: GraphIssueVirtualIndexed,
		},
		{
			name: "unknown edge target",
			snapshot: &GraphSnapshot{
				Version: 1,
				Nodes:   []GraphSnapshotNode{{ID: "memory/a.md", Path: "memory/a.md"}},
				Edges:   []GraphSnapshotEdge{{Source: "memory/a.md", Target: "memory/nope.md"}},
			},
			exists:   existsFrom("memory/a.md"),
			wantKind: GraphIssueUnknownEndpoint,
		},
		{
			name: "self edge",
			snapshot: &GraphSnapshot{
				Version: 1,
				Nodes:   []GraphSnapshotNode{{ID: "memory/a.md", Path: "memory/a.md"}},
				Edges:   []GraphSnapshotEdge{{Source: "memory/a.md", Target: "memory/a.md"}},
			},
			exists:   existsFrom("memory/a.md"),
			wantKind: GraphIssueSelfEdge,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issues := ValidateGraphSnapshotConsistency(tc.snapshot, tc.exists)
			if len(issues) == 0 {
				t.Fatalf("expected a %s issue, got none", tc.wantKind)
			}
			found := false
			for _, issue := range issues {
				if issue.Kind == tc.wantKind {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected kind %s in %v", tc.wantKind, issues)
			}
		})
	}
}

func TestValidateGraphSnapshotConsistencyEndpointByPath(t *testing.T) {
	// Edges may reference nodes by path even when the node carries a
	// different id.
	snapshot := &GraphSnapshot{
		Version: 1,
		Nodes: []GraphSnapshotNode{
			{ID: "node-1", Path: "memory/a.md"},
			{ID: "node-2", Path: "digest/d.md"},
		},
		Edges: []GraphSnapshotEdge{{Source: "memory/a.md", Target: "node-2"}},
	}
	if issues := ValidateGraphSnapshotConsistency(snapshot, existsFrom("memory/a.md", "digest/d.md")); len(issues) != 0 {
		t.Fatalf("expected consistent (endpoint by path), got %v", issues)
	}
}

func TestGraphConsistencyIssueError(t *testing.T) {
	msg := GraphConsistencyIssue{Kind: GraphIssueMissingFile, Message: "node x missing"}.Error()
	if !strings.Contains(msg, "missing-file") || !strings.Contains(msg, "node x missing") {
		t.Fatalf("unexpected error text: %s", msg)
	}
}
