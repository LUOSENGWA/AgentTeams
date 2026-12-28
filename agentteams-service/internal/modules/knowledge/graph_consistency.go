package knowledge

import (
	"fmt"
	"strings"
)

// graph_consistency.go validates a ReMe GraphSnapshot against the workspace
// files it claims to describe. ParseGraphSnapshot checks only the payload
// shape; this check answers the consistency question the KB graph relies
// on: do the snapshot's nodes actually exist on disk, and do its edges
// connect known nodes?
//
// Rules (each violation is one GraphConsistencyIssue; an empty result means
// the snapshot is consistent):
//   - version must be 1;
//   - every node needs a stable identity (id or path) and no two nodes may
//     share an id or a path;
//   - non-virtual nodes must have a workspace-relative path under memory/
//     or digest/ whose file exists;
//   - virtual nodes are synthetic category roots: they must not claim to be
//     indexed, and they have no file to check;
//   - every edge endpoint must resolve to a node (by id or by path), and
//     self-edges are rejected.
//
// The file-existence probe is injected so the check stays pure and testable
// without a workspace; production callers pass a filesystem/object-store
// lookup. A nil probe skips the existence check only (shape checks still
// run).

// GraphConsistencyIssueKind classifies one consistency violation.
type GraphConsistencyIssueKind string

const (
	GraphIssueUnsupportedVersion GraphConsistencyIssueKind = "unsupported-version"
	GraphIssueMissingIdentity    GraphConsistencyIssueKind = "missing-identity"
	GraphIssueDuplicateNode      GraphConsistencyIssueKind = "duplicate-node"
	GraphIssuePathOutsideScope   GraphConsistencyIssueKind = "path-outside-scope"
	GraphIssueMissingFile        GraphConsistencyIssueKind = "missing-file"
	GraphIssueVirtualIndexed     GraphConsistencyIssueKind = "virtual-indexed"
	GraphIssueUnknownEndpoint    GraphConsistencyIssueKind = "unknown-endpoint"
	GraphIssueSelfEdge           GraphConsistencyIssueKind = "self-edge"
)

// GraphConsistencyIssue is one violation found by ValidateGraphSnapshotConsistency.
type GraphConsistencyIssue struct {
	Kind    GraphConsistencyIssueKind
	Message string
}

// Error renders the issue for logs.
func (i GraphConsistencyIssue) Error() string {
	return fmt.Sprintf("knowledge: graph snapshot consistency: %s: %s", i.Kind, i.Message)
}

// ValidateGraphSnapshotConsistency reports every consistency violation in
// snapshot. exists, when non-nil, reports whether a workspace-relative
// path (normalized, slash-separated) names an existing file. Issues are
// returned in deterministic order (version, then nodes in snapshot order,
// then edges in snapshot order).
func ValidateGraphSnapshotConsistency(snapshot *GraphSnapshot, exists func(relPath string) bool) []GraphConsistencyIssue {
	if snapshot == nil {
		return []GraphConsistencyIssue{{Kind: GraphIssueUnsupportedVersion, Message: "nil snapshot"}}
	}
	var issues []GraphConsistencyIssue
	if snapshot.Version != 1 {
		issues = append(issues, GraphConsistencyIssue{
			Kind:    GraphIssueUnsupportedVersion,
			Message: fmt.Sprintf("version %d, want 1", snapshot.Version),
		})
	}
	byID := make(map[string]bool, len(snapshot.Nodes))
	byPath := make(map[string]bool, len(snapshot.Nodes))
	for _, node := range snapshot.Nodes {
		id := strings.TrimSpace(node.ID)
		path := normalizeSnapshotPath(node.Path)
		if id == "" && path == "" {
			issues = append(issues, GraphConsistencyIssue{
				Kind:    GraphIssueMissingIdentity,
				Message: "node has neither id nor path",
			})
			continue
		}
		if id != "" {
			if byID[id] {
				issues = append(issues, GraphConsistencyIssue{
					Kind:    GraphIssueDuplicateNode,
					Message: fmt.Sprintf("duplicate node id %q", id),
				})
			}
			byID[id] = true
		}
		if path != "" {
			if byPath[path] {
				issues = append(issues, GraphConsistencyIssue{
					Kind:    GraphIssueDuplicateNode,
					Message: fmt.Sprintf("duplicate node path %q", path),
				})
			}
			byPath[path] = true
		}
		if node.Virtual {
			if node.Indexed {
				issues = append(issues, GraphConsistencyIssue{
					Kind:    GraphIssueVirtualIndexed,
					Message: fmt.Sprintf("virtual node %q claims indexed=true", graphSnapshotNodeKey(node)),
				})
			}
			continue
		}
		if path == "" {
			issues = append(issues, GraphConsistencyIssue{
				Kind:    GraphIssuePathOutsideScope,
				Message: fmt.Sprintf("non-virtual node %q has no path", id),
			})
			continue
		}
		if !strings.HasPrefix(path, "memory/") && !strings.HasPrefix(path, "digest/") {
			issues = append(issues, GraphConsistencyIssue{
				Kind:    GraphIssuePathOutsideScope,
				Message: fmt.Sprintf("node %q path %q is outside memory/ and digest/", id, path),
			})
			continue
		}
		if exists != nil && !exists(path) {
			issues = append(issues, GraphConsistencyIssue{
				Kind:    GraphIssueMissingFile,
				Message: fmt.Sprintf("node %q path %q does not exist in workspace", id, path),
			})
		}
	}
	for _, edge := range snapshot.Edges {
		source := strings.TrimSpace(edge.Source)
		target := strings.TrimSpace(edge.Target)
		if !graphSnapshotEndpointKnown(source, byID, byPath) {
			issues = append(issues, GraphConsistencyIssue{
				Kind:    GraphIssueUnknownEndpoint,
				Message: fmt.Sprintf("edge source %q is not a snapshot node", edge.Source),
			})
			continue
		}
		if !graphSnapshotEndpointKnown(target, byID, byPath) {
			issues = append(issues, GraphConsistencyIssue{
				Kind:    GraphIssueUnknownEndpoint,
				Message: fmt.Sprintf("edge target %q is not a snapshot node", edge.Target),
			})
			continue
		}
		if source == target {
			issues = append(issues, GraphConsistencyIssue{
				Kind:    GraphIssueSelfEdge,
				Message: fmt.Sprintf("edge %q -> %q is a self-edge", source, target),
			})
		}
	}
	return issues
}

func graphSnapshotEndpointKnown(endpoint string, byID, byPath map[string]bool) bool {
	if endpoint == "" {
		return false
	}
	if byID[endpoint] {
		return true
	}
	return byPath[normalizeSnapshotPath(endpoint)]
}
