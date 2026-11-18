//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/modules/task"
)

type corpusCase struct {
	file           string
	dirName        string
	projectUID     string
	wantErr        bool
	wantInserted   int
	wantSkipped    int
	wantDeps       int
	wantConflicts  int
	wantCodes      []string
	wantQuarantine int
}

func TestLegacyCorpusSampleSet(t *testing.T) {
	ctx := context.Background()
	s, _ := newTaskStore(t)
	actor := task.Actor{Type: "system", ID: "importer"}
	cases := []corpusCase{
		{file: "happy.json", projectUID: "01ARZ3NDEKTSV4RRFFQ69G5F01", wantInserted: 3, wantDeps: 1},
		{file: "camel.json", dirName: "proj-sglang-eval", projectUID: "01ARZ3NDEKTSV4RRFFQ69G5F02", wantInserted: 1, wantCodes: []string{"V2"}},
		{file: "empty.json", projectUID: "01ARZ3NDEKTSV4RRFFQ69G5F03", wantErr: true},
		{file: "badroom.json", projectUID: "01ARZ3NDEKTSV4RRFFQ69G5F04", wantInserted: 1, wantCodes: []string{"V4", "V6"}, wantQuarantine: 1},
		{file: "cycle.json", projectUID: "01ARZ3NDEKTSV4RRFFQ69G5F05", wantInserted: 2, wantDeps: 2, wantCodes: []string{"V5"}},
		{file: "selfdep.json", projectUID: "01ARZ3NDEKTSV4RRFFQ69G5F06", wantInserted: 1, wantDeps: 1, wantCodes: []string{"V5"}},
		{file: "badtime.json", projectUID: "01ARZ3NDEKTSV4RRFFQ69G5F07", wantInserted: 1, wantCodes: []string{"V8", "V9"}},
		{file: "dualmismatch.json", projectUID: "01ARZ3NDEKTSV4RRFFQ69G5F08", wantInserted: 0, wantConflicts: 1},
		{file: "notaskid.json", projectUID: "01ARZ3NDEKTSV4RRFFQ69G5F09", wantInserted: 0, wantSkipped: 1},
		{file: "orphan.json", projectUID: "01ARZ3NDEKTSV4RRFFQ69G5F10", wantInserted: 1},
	}
	// dualmismatch: seed a live task with a diverged status first.
	if _, err := s.Create(ctx, &task.Task{ID: "d1", ProjectUID: "01ARZ3NDEKTSV4RRFFQ69G5F08", Title: "D1"}, actor); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Transition(ctx, "d1", task.ActionStart, actor, task.TransitionOpts{}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("testdata", "legacy-corpus", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			var meta map[string]any
			if err := json.Unmarshal(raw, &meta); err != nil {
				t.Fatal(err)
			}
			rep, err := s.ImportLegacyProject(ctx, task.LegacyImportRequest{
				Path: "testdata/legacy-corpus/" + tc.file, DirName: tc.dirName, ProjectUID: tc.projectUID, Meta: meta,
			}, actor)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("want error, got %+v", rep)
				}
				return
			}
			if err != nil {
				t.Fatalf("import: %v", err)
			}
			if rep.Tasks == nil || rep.Tasks.Inserted != tc.wantInserted {
				t.Fatalf("inserted = %+v, want %d", rep.Tasks, tc.wantInserted)
			}
			if tc.wantSkipped > 0 && rep.Tasks.Skipped != tc.wantSkipped {
				t.Fatalf("skipped = %d, want %d", rep.Tasks.Skipped, tc.wantSkipped)
			}
			if tc.wantDeps > 0 && rep.Tasks.Dependencies != tc.wantDeps {
				t.Fatalf("deps = %d, want %d", rep.Tasks.Dependencies, tc.wantDeps)
			}
			if rep.Conflicts != tc.wantConflicts {
				t.Fatalf("conflicts = %d, want %d", rep.Conflicts, tc.wantConflicts)
			}
			if rep.Reconciliation == nil || !rep.Reconciliation.OK {
				t.Fatalf("reconciliation = %+v", rep.Reconciliation)
			}
			codes := map[string]bool{}
			for _, e := range rep.Validation.Errors {
				codes[e.Code] = true
			}
			for _, want := range tc.wantCodes {
				if !codes[want] {
					t.Fatalf("missing validation %s in %+v", want, rep.Validation.Errors)
				}
			}
			if tc.wantQuarantine > 0 && len(rep.Validation.Quarantined) != tc.wantQuarantine {
				t.Fatalf("quarantined = %v", rep.Validation.Quarantined)
			}
		})
	}
}

// TestLegacyCorpusDirectory is the full-corpus regression harness: point
// AGENTTEAMS_LEGACY_CORPUS at an exported shared/ tree and every project
// meta.json is imported; the test fails on a panic or an import that
// leaves a batch in running state. When AGENTTEAMS_LEGACY_CORPUS_REPORT is
// set, a per-file JSON report (validation codes, inserted/skipped/conflict
// counts, failures) is written there for the reconciliation doc.
func TestLegacyCorpusDirectory(t *testing.T) {
	dir := os.Getenv("AGENTTEAMS_LEGACY_CORPUS")
	if dir == "" {
		t.Skip("AGENTTEAMS_LEGACY_CORPUS not set")
	}
	ctx := context.Background()
	s, _ := newTaskStore(t)
	actor := task.Actor{Type: "system", ID: "importer"}
	var files []string
	if err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && info.Name() == "meta.json" {
			files = append(files, path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatalf("no meta.json under %s", dir)
	}
	type fileResult struct {
		Path         string   `json:"path"`
		Category     string   `json:"category"`
		OK           bool     `json:"ok"`
		Error        string   `json:"error,omitempty"`
		BatchID      string   `json:"batch_id,omitempty"`
		Validation   []string `json:"validation_codes,omitempty"`
		Tasks        int      `json:"tasks"`
		Inserted     int      `json:"inserted"`
		Existing     int      `json:"existing"`
		Skipped      int      `json:"skipped"`
		Dependencies int      `json:"dependencies"`
		// Conflicts is the batch total from import_conflicts (project-level
		// dual-write rows plus task-status rows); ProjectConflicts is the
		// dual-write share (batch total minus the task-phase count).
		Conflicts        int `json:"conflicts"`
		ProjectConflicts int `json:"project_conflicts,omitempty"`
	}
	category := func(path string) string {
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			rel = path
		}
		switch {
		case strings.Contains(rel, "shared/cross-projects/"):
			return "cross-project"
		case strings.HasPrefix(rel, "teams/") && strings.Contains(rel, "/shared/projects/"):
			return "project-team"
		case strings.HasPrefix(rel, "teams/") && strings.Contains(rel, "/shared/tasks/"):
			return "task-team"
		case strings.HasPrefix(rel, "shared/projects/"):
			return "project-global"
		case strings.HasPrefix(rel, "shared/tasks/"):
			return "task-global"
		default:
			return "nested"
		}
	}
	var results []fileResult
	imported := 0
	failed := 0
	conflicts := 0
	projectConflicts := 0
	for i, path := range files {
		rel, _ := filepath.Rel(dir, path)
		res := fileResult{Path: rel, Category: category(path)}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		var meta map[string]any
		if err := json.Unmarshal(raw, &meta); err != nil {
			t.Logf("import %d (%s): invalid JSON: %v", i, rel, err)
			res.Error = "invalid JSON: " + err.Error()
			failed++
			results = append(results, res)
			continue
		}
		uid := task.NewID()
		report, err := s.ImportLegacyProject(ctx, task.LegacyImportRequest{Path: path, ProjectUID: uid, Meta: meta}, actor)
		if err != nil {
			t.Logf("import %d (%s): %v", i, rel, err)
			res.Error = err.Error()
			failed++
			results = append(results, res)
			continue
		}
		res.OK = true
		res.BatchID = report.BatchID
		if report.Validation != nil {
			for _, ve := range report.Validation.Errors {
				res.Validation = append(res.Validation, ve.Code)
			}
		}
		if report.Tasks != nil {
			res.Tasks = report.Tasks.Tasks
			res.Inserted = report.Tasks.Inserted
			res.Existing = report.Tasks.Existing
			res.Skipped = report.Tasks.Skipped
			res.Dependencies = report.Tasks.Dependencies
		}
		res.Conflicts = report.Conflicts
		if report.Tasks != nil {
			res.ProjectConflicts = report.Conflicts - report.Tasks.Conflicts
		}
		conflicts += res.Conflicts
		projectConflicts += res.ProjectConflicts
		imported++
		results = append(results, res)
	}
	var running int
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM import_batches WHERE status = 'running'").Scan(&running); err != nil {
		t.Fatal(err)
	}
	if running != 0 {
		t.Fatalf("running batches = %d", running)
	}
	if imported == 0 {
		t.Fatalf("imported 0 of %d", len(files))
	}
	t.Logf("corpus: %d files, %d imported, %d failed, %d conflicts (%d project-level dual-write)", len(files), imported, failed, conflicts, projectConflicts)
	if out := os.Getenv("AGENTTEAMS_LEGACY_CORPUS_REPORT"); out != "" {
		summary := map[string]any{
			"corpus":            dir,
			"files":             len(files),
			"imported":          imported,
			"failed":            failed,
			"conflicts":         conflicts,
			"project_conflicts": projectConflicts,
			"results":           results,
		}
		data, err := json.MarshalIndent(summary, "", "  ")
		if err != nil {
			t.Fatalf("marshal report: %v", err)
		}
		if err := os.WriteFile(out, data, 0o644); err != nil {
			t.Fatalf("write report: %v", err)
		}
		t.Logf("report written to %s", out)
	}
}
