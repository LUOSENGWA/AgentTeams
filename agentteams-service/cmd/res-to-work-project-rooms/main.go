// Command res-to-work-project-rooms is the one-time, idempotent backfill
// that moves project-room bindings from res.project_rooms (frozen,
// read-only after this runs) to work.project_rooms (work 0067 shape).
//
// It reads res only and writes work only. Every res row is copied verbatim
// (room_id, project_uid, team_uid, role, is_primary, room_kind, bound_by,
// created_at, invalidated_at, invalid_reason) so invalidated bindings stay
// auditable in work too. A work row for the same room_id bound to a
// different project is a conflict: it is reported and never overwritten.
// A work row already bound to the same project is skipped, so re-running
// the tool (dry-run or -apply) is a no-op.
//
// Default is dry-run: no work writes happen unless -apply is given. Run
// the work migrations (0067) before -apply.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/db"
)

type action struct {
	Action     string `json:"action"`
	RoomID     string `json:"room_id"`
	ProjectUID string `json:"project_uid,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

type report struct {
	GeneratedAt string   `json:"generated_at"`
	DryRun      bool     `json:"dry_run"`
	ResRows     int      `json:"res_rows"`
	WorkRows    int      `json:"work_rows_before"`
	Copied      int      `json:"copied"`
	Skipped     int      `json:"skipped"`
	Conflicts   int      `json:"conflicts"`
	Actions     []action `json:"actions"`
}

type binding struct {
	RoomID        string
	ProjectUID    string
	TeamUID       sql.NullString
	Role          string
	IsPrimary     int
	RoomKind      string
	BoundBy       string
	CreatedAt     time.Time
	InvalidatedAt sql.NullTime
	InvalidReason sql.NullString
}

func main() {
	workDSN := flag.String("work-dsn", os.Getenv("AGENTTEAMS_SERVICE_WORK_DSN"), "work schema DSN")
	resDSN := flag.String("res-dsn", os.Getenv("AGENTTEAMS_SERVICE_RES_DSN"), "res schema DSN (read-only source)")
	apply := flag.Bool("apply", false, "write copied rows to work (default: dry-run)")
	reportPath := flag.String("report", "", "report output path (.json)")
	flag.Parse()
	if *workDSN == "" || *resDSN == "" {
		fmt.Fprintln(os.Stderr, "res-to-work-project-rooms: -work-dsn and -res-dsn are required")
		os.Exit(2)
	}
	ctx := context.Background()
	work, err := db.Open(ctx, *workDSN)
	if err != nil {
		fatal("open work", err)
	}
	defer work.Close()
	res, err := db.Open(ctx, *resDSN)
	if err != nil {
		fatal("open res", err)
	}
	defer res.Close()
	rep, err := run(ctx, res, work, *apply)
	if err != nil {
		fatal("backfill", err)
	}
	raw, _ := json.MarshalIndent(rep, "", "  ")
	if *reportPath == "" {
		*reportPath = filepath.Join("state", "r1-2", "RES-TO-WORK-PROJECT-ROOMS-"+time.Now().UTC().Format("20060102-150405")+".json")
	}
	if err := os.MkdirAll(filepath.Dir(*reportPath), 0o755); err != nil {
		fatal("mkdir report", err)
	}
	if err := os.WriteFile(*reportPath, raw, 0o644); err != nil {
		fatal("write report", err)
	}
	fmt.Printf("res-to-work-project-rooms: res=%d copied=%d skipped=%d conflicts=%d dry_run=%v report=%s\n",
		rep.ResRows, rep.Copied, rep.Skipped, rep.Conflicts, rep.DryRun, *reportPath)
	if rep.Conflicts > 0 {
		os.Exit(1)
	}
}

func fatal(what string, err error) {
	fmt.Fprintf(os.Stderr, "res-to-work-project-rooms: %s: %v\n", what, err)
	os.Exit(1)
}

func run(ctx context.Context, res, work *sql.DB, apply bool) (*report, error) {
	rep := &report{GeneratedAt: time.Now().UTC().Format(time.RFC3339), DryRun: !apply, Actions: []action{}}
	src, err := loadResBindings(ctx, res)
	if err != nil {
		return nil, err
	}
	rep.ResRows = len(src)
	existing, err := loadWorkBindings(ctx, work)
	if err != nil {
		return nil, err
	}
	rep.WorkRows = len(existing)
	for _, b := range src {
		if cur, ok := existing[b.RoomID]; ok {
			if cur == b.ProjectUID {
				rep.Skipped++
				rep.Actions = append(rep.Actions, action{Action: "skip", RoomID: b.RoomID, ProjectUID: b.ProjectUID, Reason: "already bound to the same project in work"})
			} else {
				rep.Conflicts++
				rep.Actions = append(rep.Actions, action{Action: "conflict", RoomID: b.RoomID, ProjectUID: b.ProjectUID, Reason: "work already binds this room to " + cur})
			}
			continue
		}
		if apply {
			if err := insertWorkBinding(ctx, work, b); err != nil {
				return nil, err
			}
		}
		rep.Copied++
		rep.Actions = append(rep.Actions, action{Action: "copy", RoomID: b.RoomID, ProjectUID: b.ProjectUID})
		if apply {
			existing[b.RoomID] = b.ProjectUID
		}
	}
	sort.SliceStable(rep.Actions, func(i, j int) bool { return rep.Actions[i].RoomID < rep.Actions[j].RoomID })
	return rep, nil
}

func loadResBindings(ctx context.Context, res *sql.DB) ([]binding, error) {
	rows, err := res.QueryContext(ctx,
		"SELECT room_id, project_uid, team_uid, role, is_primary, COALESCE(room_kind,''), COALESCE(bound_by,'api'), created_at, invalidated_at, invalid_reason FROM project_rooms ORDER BY room_id")
	if err != nil {
		return nil, fmt.Errorf("read res.project_rooms: %w", err)
	}
	defer rows.Close()
	var out []binding
	for rows.Next() {
		var b binding
		if err := rows.Scan(&b.RoomID, &b.ProjectUID, &b.TeamUID, &b.Role, &b.IsPrimary, &b.RoomKind, &b.BoundBy, &b.CreatedAt, &b.InvalidatedAt, &b.InvalidReason); err != nil {
			return nil, fmt.Errorf("scan res.project_rooms: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func loadWorkBindings(ctx context.Context, work *sql.DB) (map[string]string, error) {
	rows, err := work.QueryContext(ctx, "SELECT room_id, project_uid FROM project_rooms")
	if err != nil {
		return nil, fmt.Errorf("read work.project_rooms: %w", err)
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var roomID, projectUID string
		if err := rows.Scan(&roomID, &projectUID); err != nil {
			return nil, fmt.Errorf("scan work.project_rooms: %w", err)
		}
		out[roomID] = projectUID
	}
	return out, rows.Err()
}

func insertWorkBinding(ctx context.Context, work *sql.DB, b binding) error {
	_, err := work.ExecContext(ctx,
		"INSERT INTO project_rooms (room_id, project_uid, team_uid, role, is_primary, room_kind, bound_by, created_at, invalidated_at, invalid_reason) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		b.RoomID, b.ProjectUID, nullStr(b.TeamUID), b.Role, b.IsPrimary, b.RoomKind, b.BoundBy, b.CreatedAt, b.InvalidatedAt, b.InvalidReason)
	if err != nil {
		return fmt.Errorf("insert work.project_rooms %q: %w", b.RoomID, err)
	}
	return nil
}

func nullStr(v sql.NullString) any {
	if v.Valid {
		return v.String
	}
	return nil
}
