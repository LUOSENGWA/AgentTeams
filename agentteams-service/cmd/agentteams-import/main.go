// Command agentteams-import imports controller Team CR JSON into the service
// res schema (teams + team_projections). It is the offline arm of R2-4: the
// service DB is the authority (D39), the controller annotation is optional.
//
// Input: a kubectl List ("items": [...]), an array of Team objects, or one
// Team object. Output: one summary line plus per-item errors on stderr.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"os"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/db"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/modules/resources"
)

func main() {
	file := flag.String("file", "", "Team JSON file (List, array or single object)")
	resDSN := flag.String("res-dsn", os.Getenv("AGENTTEAMS_SERVICE_RES_DSN"), "res schema DSN (default env AGENTTEAMS_SERVICE_RES_DSN)")
	opsDSN := flag.String("ops-dsn", os.Getenv("AGENTTEAMS_SERVICE_OPS_DSN"), "ops schema DSN; when set the importer runs migrations first")
	dryRun := flag.Bool("dry-run", false, "parse and count only; no database writes")
	flag.Parse()
	if *file == "" {
		log.Fatal("agentteams-import: -file is required")
	}
	items, err := loadTeams(*file)
	if err != nil {
		log.Fatalf("agentteams-import: %v", err)
	}
	if *dryRun {
		fmt.Printf("parsed teams: %d (dry-run)\n", len(items))
		return
	}
	if *resDSN == "" {
		log.Fatal("agentteams-import: -res-dsn or AGENTTEAMS_SERVICE_RES_DSN is required")
	}
	ctx := context.Background()
	if *opsDSN != "" {
		lg := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
		if err := db.Migrate(ctx, *resDSN, *opsDSN, "agentteams-import", lg); err != nil {
			log.Fatalf("agentteams-import: migrate: %v", err)
		}
	}
	pool, err := db.Open(ctx, *resDSN)
	if err != nil {
		log.Fatalf("agentteams-import: open res: %v", err)
	}
	defer pool.Close()

	result, err := resources.NewSQLStore(pool).ImportTeams(ctx, items)
	if err != nil {
		log.Fatalf("agentteams-import: %v", err)
	}
	fmt.Printf("imported teams: created=%d updated=%d unchanged=%d errors=%d\n",
		result.Created, result.Updated, result.Unchanged, len(result.Errors))
	for _, e := range result.Errors {
		fmt.Fprintln(os.Stderr, "error:", e)
	}
	if len(result.Errors) > 0 {
		os.Exit(1)
	}
}

// loadTeams accepts the three shapes kubectl users produce: a List object, a
// bare array, or one object.
func loadTeams(path string) ([]json.RawMessage, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%s is empty", path)
	}
	switch trimmed[0] {
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, fmt.Errorf("decode array: %w", err)
		}
		return items, nil
	case '{':
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &probe); err != nil {
			return nil, fmt.Errorf("decode object: %w", err)
		}
		if itemsRaw, ok := probe["items"]; ok {
			var items []json.RawMessage
			if err := json.Unmarshal(itemsRaw, &items); err != nil {
				return nil, fmt.Errorf("decode items: %w", err)
			}
			return items, nil
		}
		return []json.RawMessage{json.RawMessage(trimmed)}, nil
	default:
		return nil, fmt.Errorf("%s is not a JSON object or array", path)
	}
}
