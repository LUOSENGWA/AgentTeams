package reme

// mcp_tools.go is the unified MCP tool surface over the canonical
// workspace (T-09, map §2.2 item 22): memory_search, memory_read and
// memory_remember, backed by the runtime-neutral memory/ + digest/
// layout instead of any runtime-local store. The Python TeamHarness
// bridge (plugins/teamharness/mcp/memory_tool.py) exposes the same
// three names over the controller Memory API; this Go surface is the
// canonical-workspace counterpart so every runtime adapter can offer
// the identical tool face.
//
// Discipline, mirroring the Python bridge: the caller never supplies
// identity or provenance (agent_id / actor / provenance / source and
// friends are rejected, not ignored); writes are non-destructive and
// idempotent (identical content dedupes by SHA-256, differing content
// is kept as a .conflict-<sha8> sibling, never overwriting); paths are
// confined to memory/ and digest/ *.md files.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Memory tool names (unified surface).
const (
	ToolMemorySearch   = "memory_search"
	ToolMemoryRead     = "memory_read"
	ToolMemoryRemember = "memory_remember"
)

const (
	memoryToolDefaultLimit = 10
	memoryToolMaxLimit     = 50
)

// MemoryToolSpec is one entry of the unified tools/list face.
type MemoryToolSpec struct {
	Name        string
	Description string
	InputSchema map[string]any
}

// MemoryToolSpecs returns the unified tool list in a stable order.
func MemoryToolSpecs() []MemoryToolSpec {
	return []MemoryToolSpec{
		{
			Name:        ToolMemorySearch,
			Description: "Search the agent's canonical memory/ and digest/ markdown for a query string.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string"},
					"limit": map[string]any{"type": "integer"},
				},
				"required": []string{"query"},
			},
		},
		{
			Name:        ToolMemoryRead,
			Description: "Read one canonical memory/ or digest/ markdown file by workspace-relative path.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": map[string]any{"type": "string"},
				},
				"required": []string{"path"},
			},
		},
		{
			Name:        ToolMemoryRemember,
			Description: "Store a markdown note under memory/ (dedupe by content hash; conflicts kept as siblings).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"key":     map[string]any{"type": "string"},
					"content": map[string]any{"type": "string"},
				},
				"required": []string{"key", "content"},
			},
		},
	}
}

// MemorySearchHit is one memory_search match.
type MemorySearchHit struct {
	Path    string // workspace-relative, e.g. memory/notes.md
	Snippet string // first line containing the query
}

// MemoryToolResult is the dispatch result for one tool call.
type MemoryToolResult struct {
	Tool    string
	Path    string // memory_read / memory_remember destination
	SHA256  string // memory_remember content hash
	Action  string // memory_remember: "written" | "deduped" | "conflict-kept"
	Content string // memory_read file content
	Hits    []MemorySearchHit
}

// forbiddenMemoryToolFields are caller-supplied identity/provenance
// fields the unified surface never accepts.
var forbiddenMemoryToolFields = []string{
	"agent_id", "agentid", "actor", "identity", "provenance", "source", "owner", "principal",
}

func rejectForbiddenMemoryToolArgs(args map[string]any) error {
	for key := range args {
		normalized := strings.ToLower(strings.ReplaceAll(key, "-", "_"))
		for _, forbidden := range forbiddenMemoryToolFields {
			if normalized == forbidden {
				return fmt.Errorf("reme: memory tool: caller-supplied field %q is not accepted", key)
			}
		}
	}
	return nil
}

func memoryToolStringArg(args map[string]any, name string) (string, error) {
	raw, ok := args[name]
	if !ok {
		return "", fmt.Errorf("reme: memory tool: missing %q", name)
	}
	s, ok := raw.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "", fmt.Errorf("reme: memory tool: %q must be a non-empty string", name)
	}
	return s, nil
}

func memoryToolLimitArg(args map[string]any) (int, error) {
	raw, ok := args["limit"]
	if !ok {
		return memoryToolDefaultLimit, nil
	}
	switch v := raw.(type) {
	case int:
		if v < 1 {
			return 0, errors.New("reme: memory tool: limit must be >= 1")
		}
		if v > memoryToolMaxLimit {
			return memoryToolMaxLimit, nil
		}
		return v, nil
	case float64:
		if v < 1 {
			return 0, errors.New("reme: memory tool: limit must be >= 1")
		}
		if v > memoryToolMaxLimit {
			return memoryToolMaxLimit, nil
		}
		return int(v), nil
	default:
		return 0, errors.New("reme: memory tool: limit must be an integer")
	}
}

// validateMemoryRelPath confines rel to memory/ or digest/ *.md files.
func validateMemoryRelPath(rel string) (string, error) {
	if strings.Contains(rel, "\\") || path.IsAbs(rel) || strings.Contains(rel, "..") {
		return "", fmt.Errorf("reme: memory tool: invalid path %q", rel)
	}
	clean := path.Clean(rel)
	if !strings.HasPrefix(clean, "memory/") && !strings.HasPrefix(clean, "digest/") {
		return "", fmt.Errorf("reme: memory tool: path %q is outside memory/ and digest/", rel)
	}
	if !strings.HasSuffix(clean, ".md") {
		return "", fmt.Errorf("reme: memory tool: path %q is not a .md file", rel)
	}
	return clean, nil
}

// validateRememberKey confines a remember key to memory/ *.md files.
func validateRememberKey(key string) (string, error) {
	if strings.Contains(key, "\\") || path.IsAbs(key) || strings.Contains(key, "..") {
		return "", fmt.Errorf("reme: memory tool: invalid key %q", key)
	}
	clean := path.Clean(key)
	if strings.HasPrefix(clean, "memory/") {
		clean = strings.TrimPrefix(clean, "memory/")
	}
	if clean == "." || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("reme: memory tool: invalid key %q", key)
	}
	if !strings.HasSuffix(clean, ".md") {
		return "", fmt.Errorf("reme: memory tool: key %q is not a .md file", key)
	}
	return "memory/" + clean, nil
}

func walkCanonicalMarkdown(ctx context.Context, workspaceDir string) ([]string, error) {
	var rels []string
	for _, top := range []string{"memory", "digest"} {
		root := filepath.Join(workspaceDir, top)
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
				return nil
			}
			rel, err := filepath.Rel(workspaceDir, p)
			if err != nil {
				return err
			}
			rels = append(rels, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(rels)
	return rels, nil
}

func searchMemory(ctx context.Context, workspaceDir, query string, limit int) ([]MemorySearchHit, error) {
	rels, err := walkCanonicalMarkdown(ctx, workspaceDir)
	if err != nil {
		return nil, err
	}
	needle := strings.ToLower(query)
	var hits []MemorySearchHit
	for _, rel := range rels {
		if len(hits) >= limit {
			break
		}
		content, err := os.ReadFile(filepath.Join(workspaceDir, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(content), "\n") {
			if strings.Contains(strings.ToLower(line), needle) {
				hits = append(hits, MemorySearchHit{Path: rel, Snippet: strings.TrimSpace(line)})
				break
			}
		}
	}
	return hits, nil
}

func rememberMemory(workspaceDir, key, content string) (*MemoryToolResult, error) {
	target, err := validateRememberKey(key)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(content))
	shaHex := hex.EncodeToString(sum[:])
	dst := filepath.Join(workspaceDir, filepath.FromSlash(target))
	existing, readErr := os.ReadFile(dst)
	if readErr == nil {
		existingSum := sha256.Sum256(existing)
		if hex.EncodeToString(existingSum[:]) == shaHex {
			return &MemoryToolResult{Tool: ToolMemoryRemember, Path: target, SHA256: shaHex, Action: "deduped"}, nil
		}
		sibling := conflictSiblingRel(target, shaHex)
		if err := writeMigrationFile(filepath.Join(workspaceDir, filepath.FromSlash(sibling)), []byte(content)); err != nil {
			return nil, err
		}
		return &MemoryToolResult{Tool: ToolMemoryRemember, Path: sibling, SHA256: shaHex, Action: "conflict-kept"}, nil
	}
	if err := writeMigrationFile(dst, []byte(content)); err != nil {
		return nil, err
	}
	return &MemoryToolResult{Tool: ToolMemoryRemember, Path: target, SHA256: shaHex, Action: "written"}, nil
}

func readMemory(workspaceDir, rel string) (*MemoryToolResult, error) {
	clean, err := validateMemoryRelPath(rel)
	if err != nil {
		return nil, err
	}
	content, err := os.ReadFile(filepath.Join(workspaceDir, filepath.FromSlash(clean)))
	if err != nil {
		return nil, fmt.Errorf("reme: memory tool: read %q: %w", clean, err)
	}
	return &MemoryToolResult{Tool: ToolMemoryRead, Path: clean, Content: string(content)}, nil
}

// DispatchMemoryTool runs one unified MCP memory tool against the
// canonical workspace. Unknown tool names and caller-supplied identity
// or provenance fields are errors.
func DispatchMemoryTool(ctx context.Context, workspaceDir, name string, args map[string]any) (*MemoryToolResult, error) {
	if args == nil {
		args = map[string]any{}
	}
	if err := rejectForbiddenMemoryToolArgs(args); err != nil {
		return nil, err
	}
	switch name {
	case ToolMemorySearch:
		query, err := memoryToolStringArg(args, "query")
		if err != nil {
			return nil, err
		}
		limit, err := memoryToolLimitArg(args)
		if err != nil {
			return nil, err
		}
		hits, err := searchMemory(ctx, workspaceDir, query, limit)
		if err != nil {
			return nil, err
		}
		return &MemoryToolResult{Tool: name, Hits: hits}, nil
	case ToolMemoryRead:
		rel, err := memoryToolStringArg(args, "path")
		if err != nil {
			return nil, err
		}
		return readMemory(workspaceDir, rel)
	case ToolMemoryRemember:
		key, err := memoryToolStringArg(args, "key")
		if err != nil {
			return nil, err
		}
		content, err := memoryToolStringArg(args, "content")
		if err != nil {
			return nil, err
		}
		return rememberMemory(workspaceDir, key, content)
	default:
		return nil, fmt.Errorf("reme: memory tool: unknown tool %q", name)
	}
}
