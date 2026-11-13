// Package taskforge owns the work-schema migration bundle (R3-1). The module
// is deliberately DDL-only for now: it proves the T1 schema on both engines
// and gives the future taskforge process a deterministic migration entry
// point. It never touches res/ops; see README.md for the R3-0 decisions.
package taskforge

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Migration is one versioned, single-statement work-schema file.
type Migration struct {
	Version  int
	Name     string
	SQL      string
	Checksum string
}

// Migrations returns the embedded migrations ordered by version.
func Migrations() ([]Migration, error) {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return nil, fmt.Errorf("taskforge: read migrations: %w", err)
	}
	var out []Migration
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		prefix, _, ok := strings.Cut(entry.Name(), "_")
		if !ok {
			return nil, fmt.Errorf("taskforge: migration %q has no version prefix", entry.Name())
		}
		version, err := strconv.Atoi(prefix)
		if err != nil {
			return nil, fmt.Errorf("taskforge: migration %q: %w", entry.Name(), err)
		}
		raw, err := migrationFS.ReadFile("migrations/" + entry.Name())
		if err != nil {
			return nil, fmt.Errorf("taskforge: read %q: %w", entry.Name(), err)
		}
		sum := sha256.Sum256(raw)
		out = append(out, Migration{
			Version: version, Name: entry.Name(),
			SQL: string(raw), Checksum: hex.EncodeToString(sum[:]),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	for i := 1; i < len(out); i++ {
		if out[i].Version == out[i-1].Version {
			return nil, fmt.Errorf("taskforge: duplicate migration version %d", out[i].Version)
		}
	}
	return out, nil
}

const schemaMigrationsDDL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
  version INT NOT NULL PRIMARY KEY,
  name VARCHAR(128) NOT NULL,
  checksum_sha256 CHAR(64) NOT NULL,
  applied_at DATETIME(6) NOT NULL
)`

// Apply runs every pending migration once. Existing versions must have the
// same checksum; a changed file is an error (no silent drift). DDL is
// idempotent (IF NOT EXISTS), so a crash between the DDL and the ledger
// insert is repaired by re-running.
func Apply(ctx context.Context, db *sql.DB, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}
	if _, err := db.ExecContext(ctx, schemaMigrationsDDL); err != nil {
		return fmt.Errorf("taskforge: create schema_migrations: %w", err)
	}
	migrations, err := Migrations()
	if err != nil {
		return err
	}
	for _, migration := range migrations {
		var checksum string
		err := db.QueryRowContext(ctx,
			"SELECT checksum_sha256 FROM schema_migrations WHERE version = ?", migration.Version).Scan(&checksum)
		switch {
		case err == nil:
			if checksum != migration.Checksum {
				return fmt.Errorf("taskforge: migration %s checksum changed (db=%s file=%s)",
					migration.Name, checksum, migration.Checksum)
			}
			continue
		case err != sql.ErrNoRows:
			return fmt.Errorf("taskforge: read migration %s: %w", migration.Name, err)
		}
		if _, err := db.ExecContext(ctx, migration.SQL); err != nil {
			return fmt.Errorf("taskforge: apply %s: %w", migration.Name, err)
		}
		if _, err := db.ExecContext(ctx,
			"INSERT INTO schema_migrations (version, name, checksum_sha256, applied_at) VALUES (?, ?, ?, ?)",
			migration.Version, migration.Name, migration.Checksum, time.Now().UTC()); err != nil {
			return fmt.Errorf("taskforge: record %s: %w", migration.Name, err)
		}
		logger.Info("taskforge migration applied", "version", migration.Version, "name", migration.Name)
	}
	return nil
}
