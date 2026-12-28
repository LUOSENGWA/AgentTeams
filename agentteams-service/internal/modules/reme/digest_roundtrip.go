package reme

// digest_roundtrip.go is the W3 digest-segment round-trip check.
//
// W3 normalizes the workspace to memory/ + digest/ segments (manager.go
// spawns with daily_dir=memory, digest_dir=digest). The digest segment is
// the only content the KB agent indexer treats as a digest node; a
// digest write that does not read back byte-identical would silently
// corrupt the graph projection. DigestRoundTrip writes a digest segment,
// reads it back through the same path rules, and verifies the content by
// SHA-256. It exists so migration/verification tooling can prove the
// digest plane is intact after a workspace move or version change.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DigestRoundTripResult reports one verified digest write/read cycle.
type DigestRoundTripResult struct {
	RelPath string // workspace-relative, e.g. digest/weekly.md
	SHA256  string // hex SHA-256 of the written (and re-read) content
	Bytes   int
}

// validateDigestRelPath confines a digest segment to digest/**/*.md and
// rejects absolute paths, dot segments, and empty names.
func validateDigestRelPath(rel string) (string, error) {
	clean := filepath.ToSlash(strings.TrimSpace(rel))
	if clean == "" {
		return "", errors.New("reme: digest round-trip: empty digest path")
	}
	if filepath.IsAbs(clean) || strings.HasPrefix(clean, "/") ||
		strings.Contains(clean, "\\") || strings.Contains(clean, "..") {
		return "", fmt.Errorf("reme: digest round-trip: unsafe digest path %q", rel)
	}
	if !strings.HasPrefix(clean, "digest/") || !strings.HasSuffix(strings.ToLower(clean), ".md") {
		return "", fmt.Errorf("reme: digest round-trip: %q is not a digest/*.md path", rel)
	}
	return clean, nil
}

// WriteDigestSegment writes content to workspaceDir/<rel> after path
// validation. It returns the normalized workspace-relative path.
func WriteDigestSegment(workspaceDir, rel string, content []byte) (string, error) {
	ws := strings.TrimSpace(workspaceDir)
	if ws == "" {
		return "", errors.New("reme: digest round-trip: empty workspace dir")
	}
	clean, err := validateDigestRelPath(rel)
	if err != nil {
		return "", err
	}
	dest := filepath.Join(ws, filepath.FromSlash(clean))
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", fmt.Errorf("reme: digest round-trip: mkdir %s: %w", filepath.Dir(dest), err)
	}
	if err := os.WriteFile(dest, content, 0o644); err != nil {
		return "", fmt.Errorf("reme: digest round-trip: write %s: %w", dest, err)
	}
	return clean, nil
}

// ReadDigestSegment reads workspaceDir/<rel> after path validation.
func ReadDigestSegment(workspaceDir, rel string) ([]byte, error) {
	ws := strings.TrimSpace(workspaceDir)
	if ws == "" {
		return nil, errors.New("reme: digest round-trip: empty workspace dir")
	}
	clean, err := validateDigestRelPath(rel)
	if err != nil {
		return nil, err
	}
	content, err := os.ReadFile(filepath.Join(ws, filepath.FromSlash(clean)))
	if err != nil {
		return nil, fmt.Errorf("reme: digest round-trip: read %s: %w", clean, err)
	}
	return content, nil
}

// DigestRoundTrip writes content as a digest segment and reads it back,
// verifying byte identity by SHA-256. A mismatch (or any I/O error) is
// returned; the written file is left in place for inspection.
func DigestRoundTrip(ctx context.Context, workspaceDir, rel string, content []byte) (*DigestRoundTripResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	clean, err := WriteDigestSegment(workspaceDir, rel, content)
	if err != nil {
		return nil, err
	}
	back, err := ReadDigestSegment(workspaceDir, clean)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	want := sha256.Sum256(content)
	got := sha256.Sum256(back)
	if hex.EncodeToString(want[:]) != hex.EncodeToString(got[:]) {
		return nil, fmt.Errorf("reme: digest round-trip: %s content changed in transit (want %x, got %x)",
			clean, want, got)
	}
	return &DigestRoundTripResult{
		RelPath: clean,
		SHA256:  hex.EncodeToString(want[:]),
		Bytes:   len(back),
	}, nil
}
