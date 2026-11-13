//go:build integration

package taskforge

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

// TestApplyWorkSchema builds a throwaway database on the DSN's server, applies
// the embedded T1 work migrations twice, checks the table/generated-column
// set, and verifies checksum drift is rejected.
func TestApplyWorkSchema(t *testing.T) {
	dsn := os.Getenv("AGENTTEAMS_TEST_WORK_DSN")
	if dsn == "" {
		dsn = os.Getenv("AGENTTEAMS_TEST_RES_DSN")
	}
	if dsn == "" {
		t.Skip("integration: set AGENTTEAMS_TEST_WORK_DSN or AGENTTEAMS_TEST_RES_DSN")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse DSN: %v", err)
	}
	const dbName = "taskforge_t1_test"
	serverCfg := *cfg
	serverCfg.DBName = ""
	server, err := sql.Open("mysql", serverCfg.FormatDSN())
	if err != nil {
		t.Fatalf("open server: %v", err)
	}
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if _, err := server.ExecContext(ctx, "DROP DATABASE IF EXISTS "+dbName); err != nil {
		t.Fatalf("drop db: %v", err)
	}
	if _, err := server.ExecContext(ctx, "CREATE DATABASE "+dbName); err != nil {
		t.Fatalf("create db: %v", err)
	}
	defer func() {
		_, _ = server.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+dbName)
	}()

	workCfg := *cfg
	workCfg.DBName = dbName
	db, err := sql.Open("mysql", workCfg.FormatDSN())
	if err != nil {
		t.Fatalf("open work: %v", err)
	}
	defer db.Close()

	if err := Apply(ctx, db, nil); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	var tables int
	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = ? AND table_type = 'BASE TABLE'",
		dbName).Scan(&tables); err != nil {
		t.Fatalf("count tables: %v", err)
	}
	if tables != 17 {
		t.Fatalf("tables = %d, want 17 (16 work + schema_migrations)", tables)
	}
	var generated int
	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = ? AND generation_expression <> ''",
		dbName).Scan(&generated); err != nil {
		t.Fatalf("count generated: %v", err)
	}
	if generated < 1 {
		t.Fatalf("generated columns = %d, want projects.owner_team_key", generated)
	}
	var ownerKeyGenerated int
	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = ? AND table_name = 'projects' AND column_name = 'owner_team_key' AND generation_expression <> ''",
		dbName).Scan(&ownerKeyGenerated); err != nil {
		t.Fatalf("check owner_team_key: %v", err)
	}
	if ownerKeyGenerated != 1 {
		t.Fatal("projects.owner_team_key is not a generated column")
	}
	var applied int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&applied); err != nil {
		t.Fatalf("count migrations: %v", err)
	}
	if applied != 18 {
		t.Fatalf("schema_migrations = %d, want 14", applied)
	}

	if err := Apply(ctx, db, nil); err != nil {
		t.Fatalf("second apply: %v", err)
	}

	if _, err := db.ExecContext(ctx,
		"UPDATE schema_migrations SET checksum_sha256 = ? WHERE version = 1", strings.Repeat("0", 64)); err != nil {
		t.Fatalf("tamper checksum: %v", err)
	}
	err = Apply(ctx, db, nil)
	if err == nil || !strings.Contains(err.Error(), "checksum changed") {
		t.Fatalf("checksum drift err = %v, want checksum changed", err)
	}
	_ = fmt.Sprint()
}
