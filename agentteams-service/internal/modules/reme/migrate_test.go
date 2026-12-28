package reme

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMigrateDailyToMemoryCopiesAndSkipsNonMarkdown(t *testing.T) {
	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "daily", "2026-11-19.md"), "# Daily\nhello\n")
	writeTestFile(t, filepath.Join(ws, "daily", "2026-11-19", "notes.md"), "nested note\n")
	writeTestFile(t, filepath.Join(ws, "daily", "skip.txt"), "not markdown\n")

	report, err := MigrateDailyToMemory(context.Background(), ws)
	if err != nil {
		t.Fatal(err)
	}
	if report.Copied != 2 || report.Deduped != 0 || report.Conflicts != 0 {
		t.Fatalf("unexpected report: %+v", report)
	}
	if got := readTestFile(t, filepath.Join(ws, "memory", "2026-11-19.md")); got != "# Daily\nhello\n" {
		t.Fatalf("copied content mismatch: %q", got)
	}
	if got := readTestFile(t, filepath.Join(ws, "memory", "2026-11-19", "notes.md")); got != "nested note\n" {
		t.Fatalf("nested copy mismatch: %q", got)
	}
	if _, err := os.Stat(filepath.Join(ws, "memory", "skip.txt")); !os.IsNotExist(err) {
		t.Fatalf("non-markdown file was migrated: %v", err)
	}
	// Non-destructive: the legacy source stays in place.
	if _, err := os.Stat(filepath.Join(ws, "daily", "2026-11-19.md")); err != nil {
		t.Fatalf("source removed: %v", err)
	}
	// Sorted, deterministic entries.
	if len(report.Entries) != 2 || report.Entries[0].Source != "daily/2026-11-19.md" {
		t.Fatalf("entries not sorted as expected: %+v", report.Entries)
	}
}

func TestMigrateDailyToMemoryHashMergeDedupesIdentical(t *testing.T) {
	ws := t.TempDir()
	content := "same bytes\n"
	writeTestFile(t, filepath.Join(ws, "daily", "2026-11-20.md"), content)
	writeTestFile(t, filepath.Join(ws, "memory", "2026-11-20.md"), content)

	report, err := MigrateDailyToMemory(context.Background(), ws)
	if err != nil {
		t.Fatal(err)
	}
	if report.Deduped != 1 || report.Copied != 0 || report.Conflicts != 0 {
		t.Fatalf("unexpected report: %+v", report)
	}
	entry := report.Entries[0]
	if entry.Action != DailyMigrationDeduped {
		t.Fatalf("action = %s, want deduped", entry.Action)
	}
	sum := sha256.Sum256([]byte(content))
	if entry.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("entry SHA256 = %s, want %x", entry.SHA256, sum)
	}
	if got := readTestFile(t, filepath.Join(ws, "memory", "2026-11-20.md")); got != content {
		t.Fatalf("target changed on dedupe: %q", got)
	}
}

func TestMigrateDailyToMemoryKeepsConflict(t *testing.T) {
	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "daily", "2026-11-21.md"), "incoming version\n")
	writeTestFile(t, filepath.Join(ws, "memory", "2026-11-21.md"), "existing version\n")

	report, err := MigrateDailyToMemory(context.Background(), ws)
	if err != nil {
		t.Fatal(err)
	}
	if report.Conflicts != 1 || report.Copied != 0 {
		t.Fatalf("unexpected report: %+v", report)
	}
	entry := report.Entries[0]
	if entry.Action != DailyMigrationConflictKept {
		t.Fatalf("action = %s, want conflict-kept", entry.Action)
	}
	if !strings.HasPrefix(entry.Target, "memory/2026-11-21.conflict-") || !strings.HasSuffix(entry.Target, ".md") {
		t.Fatalf("unexpected conflict target: %s", entry.Target)
	}
	// Existing file is untouched; incoming content retained under the
	// conflict name.
	if got := readTestFile(t, filepath.Join(ws, "memory", "2026-11-21.md")); got != "existing version\n" {
		t.Fatalf("existing file overwritten: %q", got)
	}
	if got := readTestFile(t, filepath.Join(ws, filepath.FromSlash(entry.Target))); got != "incoming version\n" {
		t.Fatalf("conflict file content = %q", got)
	}

	// Idempotent: a second run rewrites the same conflict name, no new files.
	report2, err := MigrateDailyToMemory(context.Background(), ws)
	if err != nil {
		t.Fatal(err)
	}
	if report2.Conflicts != 1 || report2.Copied != 0 || report2.Deduped != 0 {
		t.Fatalf("second run report: %+v", report2)
	}
	if report2.Entries[0].Target != entry.Target {
		t.Fatalf("second run conflict target %s != first %s", report2.Entries[0].Target, entry.Target)
	}
	matches, _ := filepath.Glob(filepath.Join(ws, "memory", "2026-11-21.conflict-*.md"))
	if len(matches) != 1 {
		t.Fatalf("expected exactly one conflict file, found %v", matches)
	}
}

func TestMigrateDailyToMemoryMissingDailyIsNoop(t *testing.T) {
	ws := t.TempDir()
	report, err := MigrateDailyToMemory(context.Background(), ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Entries) != 0 {
		t.Fatalf("expected empty report, got %+v", report)
	}
}

func TestMigrateDailyToMemoryEmptyWorkspaceErrors(t *testing.T) {
	if _, err := MigrateDailyToMemory(context.Background(), "  "); err == nil {
		t.Fatal("expected error for empty workspace dir")
	}
}
