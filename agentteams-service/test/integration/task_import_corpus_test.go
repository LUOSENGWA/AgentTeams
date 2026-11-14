//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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
// leaves a batch in running state.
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
	imported := 0
	for i, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		var meta map[string]any
		if err := json.Unmarshal(raw, &meta); err != nil {
			continue
		}
		uid := task.NewID()
		if _, err := s.ImportLegacyProject(ctx, task.LegacyImportRequest{Path: path, ProjectUID: uid, Meta: meta}, actor); err != nil {
			t.Logf("import %d (%s): %v", i, path, err)
			continue
		}
		imported++
	}
	if imported == 0 {
		t.Fatalf("imported 0 of %d", len(files))
	}
	var running int
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM import_batches WHERE status = 'running'").Scan(&running); err != nil {
		t.Fatal(err)
	}
	if running != 0 {
		t.Fatalf("running batches = %d", running)
	}
	t.Logf("corpus: %d files, %d imported", len(files), imported)
}
