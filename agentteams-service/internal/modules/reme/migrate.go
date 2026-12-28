package reme

// migrate.go is the W3 workspace-layout migration tool.
//
// ReMe's pre-W3 default layout kept daily notes under daily/; the W3
// normalization spawns agents with daily_dir=memory (manager.go), so the
// KB-visible daily notes live under memory/ and digest/ only. Workspaces
// created before that change still hold daily/** markdown that the KB
// indexer and the object-store syncer never see (both scan memory/ and
// digest/ only). MigrateDailyToMemory folds that legacy content into
// memory/ without destroying anything:
//
//   - every daily/** *.md file is copied to memory/<same relative path>;
//   - if the target already holds byte-identical content (same SHA-256),
//     the source is a duplicate and is not copied again (hash merge);
//   - if the target holds different content, both versions are kept: the
//     incoming file is written to memory/<rel>.conflict-<sha8>.md next to
//     the existing file, and the existing file is never overwritten.
//
// The migration is non-destructive (daily/ is left in place) and
// idempotent: a second run reports only deduped/conflicted files and
// writes nothing new.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DailyMigrationAction is what one source file's migration produced.
type DailyMigrationAction string

const (
	// DailyMigrationCopied: the target did not exist; content was copied.
	DailyMigrationCopied DailyMigrationAction = "copied"
	// DailyMigrationDeduped: the target already held identical bytes.
	DailyMigrationDeduped DailyMigrationAction = "deduped"
	// DailyMigrationConflictKept: the target held different bytes; the
	// incoming content was retained under a .conflict-<sha8> name.
	DailyMigrationConflictKept DailyMigrationAction = "conflict-kept"
)

// DailyMigrationEntry records one migrated source file.
type DailyMigrationEntry struct {
	Source string // workspace-relative, e.g. daily/2026-11-19.md
	Target string // workspace-relative destination, e.g. memory/2026-11-19.md
	Action DailyMigrationAction
	// SHA256 is the hex SHA-256 of the source content.
	SHA256 string
}

// DailyMigrationReport summarizes one MigrateDailyToMemory run.
type DailyMigrationReport struct {
	Workspace string
	Entries   []DailyMigrationEntry
	Copied    int
	Deduped   int
	Conflicts int
}

// MigrateDailyToMemory copies legacy daily/** markdown into memory/ of the
// workspace at workspaceDir, applying the hash-merge / conflict-retention
// rules above. A missing daily/ directory is a no-op (empty report, nil
// error). Non-markdown files are ignored. The ctx is honored between files.
func MigrateDailyToMemory(ctx context.Context, workspaceDir string) (*DailyMigrationReport, error) {
	ws := strings.TrimSpace(workspaceDir)
	if ws == "" {
		return nil, errors.New("reme: daily->memory migration: empty workspace dir")
	}
	report := &DailyMigrationReport{Workspace: ws}
	srcRoot := filepath.Join(ws, "daily")
	if _, err := os.Stat(srcRoot); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return report, nil
		}
		return nil, fmt.Errorf("reme: daily->memory migration: stat daily/: %w", err)
	}
	var sources []string
	err := filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
			return nil
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		sources = append(sources, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("reme: daily->memory migration: walk daily/: %w", err)
	}
	sort.Strings(sources)
	for _, rel := range sources {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		src := filepath.Join(srcRoot, filepath.FromSlash(rel))
		dst := filepath.Join(ws, "memory", filepath.FromSlash(rel))
		content, err := os.ReadFile(src)
		if err != nil {
			return report, fmt.Errorf("reme: daily->memory migration: read %s: %w", src, err)
		}
		sum := sha256.Sum256(content)
		digest := hex.EncodeToString(sum[:])
		entry := DailyMigrationEntry{
			Source: "daily/" + rel,
			Target: "memory/" + rel,
			SHA256: digest,
		}
		existing, statErr := os.ReadFile(dst)
		switch {
		case statErr == nil:
			existingSum := sha256.Sum256(existing)
			if hex.EncodeToString(existingSum[:]) == digest {
				entry.Action = DailyMigrationDeduped
				report.Deduped++
			} else {
				conflictRel := conflictSiblingRel(rel, digest)
				if err := writeMigrationFile(filepath.Join(ws, "memory", filepath.FromSlash(conflictRel)), content); err != nil {
					return report, err
				}
				entry.Target = "memory/" + conflictRel
				entry.Action = DailyMigrationConflictKept
				report.Conflicts++
			}
		case errors.Is(statErr, os.ErrNotExist):
			if err := writeMigrationFile(dst, content); err != nil {
				return report, err
			}
			entry.Action = DailyMigrationCopied
			report.Copied++
		default:
			return report, fmt.Errorf("reme: daily->memory migration: read target %s: %w", dst, statErr)
		}
		report.Entries = append(report.Entries, entry)
	}
	return report, nil
}

// conflictSiblingRel names the retention copy for a conflicting target,
// relative to memory/: <stem>.conflict-<first 8 hex of source SHA-256>.md.
// The hash suffix makes the name deterministic (re-running the migration
// over the same pair reuses the same name instead of inventing ever-new
// copies).
func conflictSiblingRel(rel, sha256hex string) string {
	ext := filepath.Ext(rel)
	stem := strings.TrimSuffix(rel, ext)
	short := sha256hex
	if len(short) > 8 {
		short = short[:8]
	}
	return stem + ".conflict-" + short + ext
}

func writeMigrationFile(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("reme: daily->memory migration: mkdir %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return fmt.Errorf("reme: daily->memory migration: write %s: %w", path, err)
	}
	return nil
}
