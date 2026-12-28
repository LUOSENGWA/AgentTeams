package reme

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestDigestRoundTripWritesAndVerifies(t *testing.T) {
	ws := t.TempDir()
	content := []byte("# Weekly digest\n\n- [[memory/2026-11-19.md]]\n")
	result, err := DigestRoundTrip(context.Background(), ws, "digest/weekly.md", content)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	if result.SHA256 != hex.EncodeToString(sum[:]) || result.Bytes != len(content) ||
		result.RelPath != "digest/weekly.md" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if got := readTestFile(t, filepath.Join(ws, "digest", "weekly.md")); got != string(content) {
		t.Fatalf("digest file content = %q", got)
	}
}

func TestDigestRoundTripNestedPath(t *testing.T) {
	ws := t.TempDir()
	if _, err := DigestRoundTrip(context.Background(), ws, "digest/2026/weekly.md", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ws, "digest", "2026", "weekly.md")); err != nil {
		t.Fatalf("nested digest file missing: %v", err)
	}
}

func TestDigestRoundTripRejectsUnsafePaths(t *testing.T) {
	ws := t.TempDir()
	for _, rel := range []string{
		"",
		"memory/2026-11-19.md",
		"digest/weekly.txt",
		"digest/../memory/evil.md",
		"/digest/absolute.md",
		"digest\\windows.md",
		"digest/",
	} {
		if _, err := DigestRoundTrip(context.Background(), ws, rel, []byte("x")); err == nil {
			t.Fatalf("expected error for path %q", rel)
		}
		if _, err := ReadDigestSegment(ws, rel); err == nil {
			t.Fatalf("expected read error for path %q", rel)
		}
	}
}

func TestReadDigestSegmentMissingFile(t *testing.T) {
	ws := t.TempDir()
	if _, err := ReadDigestSegment(ws, "digest/nope.md"); err == nil {
		t.Fatal("expected error reading missing digest file")
	}
}

func TestDigestRoundTripContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := DigestRoundTrip(ctx, t.TempDir(), "digest/weekly.md", []byte("x")); err == nil {
		t.Fatal("expected context error")
	}
}
