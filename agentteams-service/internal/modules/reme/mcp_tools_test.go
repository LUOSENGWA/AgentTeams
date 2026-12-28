package reme

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestMemoryToolSpecsUnifiedFace(t *testing.T) {
	specs := MemoryToolSpecs()
	if len(specs) != 3 {
		t.Fatalf("expected 3 tools, got %d", len(specs))
	}
	if specs[0].Name != ToolMemorySearch || specs[1].Name != ToolMemoryRead || specs[2].Name != ToolMemoryRemember {
		t.Fatalf("unexpected tool order: %+v", specs)
	}
}

func TestDispatchMemorySearchAndRead(t *testing.T) {
	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "memory", "notes.md"), "# Notes\nThe deploy key rotates weekly.\n")
	writeTestFile(t, filepath.Join(ws, "digest", "wiki", "runbook.md"), "# Runbook\ndeploy procedure\n")
	writeTestFile(t, filepath.Join(ws, "daily", "old.md"), "deploy daily note\n")

	res, err := DispatchMemoryTool(context.Background(), ws, ToolMemorySearch, map[string]any{"query": "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hits) != 2 {
		t.Fatalf("expected 2 hits (memory+digest, not daily/), got %+v", res.Hits)
	}
	if res.Hits[0].Path != "digest/wiki/runbook.md" || res.Hits[1].Path != "memory/notes.md" {
		t.Fatalf("hits must be sorted by path: %+v", res.Hits)
	}

	read, err := DispatchMemoryTool(context.Background(), ws, ToolMemoryRead, map[string]any{"path": "memory/notes.md"})
	if err != nil {
		t.Fatal(err)
	}
	if read.Content != "# Notes\nThe deploy key rotates weekly.\n" {
		t.Fatalf("unexpected read content: %q", read.Content)
	}
	if _, err := DispatchMemoryTool(context.Background(), ws, ToolMemoryRead, map[string]any{"path": "../secret.md"}); err == nil {
		t.Fatal("path traversal must error")
	}
	if _, err := DispatchMemoryTool(context.Background(), ws, ToolMemoryRead, map[string]any{"path": "daily/old.md"}); err == nil {
		t.Fatal("daily/ reads must error (canonical layout only)")
	}
}

func TestDispatchMemoryRememberDedupeAndConflict(t *testing.T) {
	ws := t.TempDir()
	args := map[string]any{"key": "facts.md", "content": "fact one\n"}
	first, err := DispatchMemoryTool(context.Background(), ws, ToolMemoryRemember, args)
	if err != nil || first.Action != "written" || first.Path != "memory/facts.md" {
		t.Fatalf("first remember: %+v err=%v", first, err)
	}
	second, err := DispatchMemoryTool(context.Background(), ws, ToolMemoryRemember, args)
	if err != nil || second.Action != "deduped" {
		t.Fatalf("identical remember must dedupe: %+v err=%v", second, err)
	}
	conflict, err := DispatchMemoryTool(context.Background(), ws, ToolMemoryRemember, map[string]any{"key": "facts.md", "content": "fact two\n"})
	if err != nil || conflict.Action != "conflict-kept" {
		t.Fatalf("differing remember must keep conflict sibling: %+v err=%v", conflict, err)
	}
	if got := readTestFile(t, filepath.Join(ws, "memory", "facts.md")); got != "fact one\n" {
		t.Fatalf("existing file must not be overwritten: %q", got)
	}
	if _, err := os.Stat(filepath.Join(ws, "memory", "facts.conflict-"+conflict.SHA256[:8]+".md")); err != nil {
		t.Fatalf("conflict sibling missing: %v", err)
	}
	if _, err := DispatchMemoryTool(context.Background(), ws, ToolMemoryRemember, map[string]any{"key": "x.txt", "content": "y"}); err == nil {
		t.Fatal("non-.md key must error")
	}
}

func TestDispatchMemoryToolRejectsIdentityAndUnknown(t *testing.T) {
	ws := t.TempDir()
	if _, err := DispatchMemoryTool(context.Background(), ws, ToolMemorySearch, map[string]any{"query": "x", "agent_id": "agent-1"}); err == nil {
		t.Fatal("caller-supplied agent_id must error")
	}
	if _, err := DispatchMemoryTool(context.Background(), ws, ToolMemoryRemember, map[string]any{"key": "k.md", "content": "c", "provenance": "agent"}); err == nil {
		t.Fatal("caller-supplied provenance must error")
	}
	if _, err := DispatchMemoryTool(context.Background(), ws, "memory_delete", map[string]any{}); err == nil {
		t.Fatal("unknown tool must error")
	}
	if _, err := DispatchMemoryTool(context.Background(), ws, ToolMemorySearch, map[string]any{}); err == nil {
		t.Fatal("missing query must error")
	}
}
