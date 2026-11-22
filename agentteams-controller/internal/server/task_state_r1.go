// r1TaskStateBackend — the R1 (task-service) TaskStateBackend implementation
// (S4, design 33 §2.2/§2.3).
//
// Meta operations ride the task service REST surface: the service's typed
// tasks row is the write authority (U4-4), the protocol meta.json document's
// opaque residual (tasks[] plan nodes, execution identity, task_notifications,
// task_origin, reply_route, handoff fields, submission fields, ...) lives in
// tasks.metadata_json. The controller never decomposes the document beyond
// the typed-field overlay below — it sends the document verbatim to D4
// (PUT /internal/v1/tasks/{id}/meta) and rebuilds the document from
// "metadata_json residual + typed row fields" on read-back, so round-trip
// stability holds regardless of how much of the document the service mirrors
// into typed columns.
//
// Candidate-blob operations stay on OSS: content-addressed report/spec bytes
// are shared across rounds (G1(c) row-lineage fact) and are unaffected by
// the R1 cutover, so the blob face is the unchanged file backend over the
// same storage client.
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/taskforge"
)

// R1Dependencies carries the task-service REST dependencies the r1 backend
// needs beyond object storage (S4). Wired once in app.go where the taskforge
// client already exists (the same client the taskforge gateway and the
// reconcile closure use — identical credentials, no second secret).
type R1Dependencies struct {
	// Client is the signed task-service HTTP client (nil = unwired).
	Client *taskforge.Client
	// Audience scopes v1 claims to the service module.
	Audience string
}

// r1TaskStateBackend maps the five TaskStateBackend primitives onto the R1
// service. The version token is tasks.version rendered as a base-10 string
// (design 33 §2.2 CAS alignment); the token is opaque to protocol handlers.
type r1TaskStateBackend struct {
	client   func() *taskforge.Client
	audience string
	oss      oss.StorageClient
	blobs    *fileTaskStateBackend // blob face: unchanged OSS semantics
}

func newR1TaskStateBackend(deps *R1Dependencies, sc oss.StorageClient) *r1TaskStateBackend {
	return &r1TaskStateBackend{
		client:   func() *taskforge.Client { return deps.Client },
		audience: deps.Audience,
		oss:      sc,
		blobs:    newFileTaskStateBackend(sc),
	}
}

// r1TypedFields is the row-field overlay applied on document reconstruction.
// Row fields win over residual fields (the row is the write authority);
// empty row fields never inject keys into the document (round-trip
// byte-stability of the residual face).
type r1TypedFields struct {
	ID           string `json:"id"`
	Status       string `json:"status"`
	Title        string `json:"title"`
	Description  string `json:"description"`
	TaskKind     string `json:"task_kind"`
	TeamID       string `json:"team_id"`
	MainTaskID   string `json:"main_task_id"`
	SubmissionID string `json:"submission_id"`
	Version      int64  `json:"version"`
}

// r1ReconstructDocument rebuilds the protocol meta.json document from the
// row: the metadata_json residual is the base, typed row fields are overlaid
// under their protocol names. The mapping is deliberately minimal — only
// fields whose protocol name plainly corresponds to the row column; everything
// else stays in the residual untouched.
func r1ReconstructDocument(residual json.RawMessage, f r1TypedFields) ([]byte, error) {
	doc := map[string]any{}
	if len(residual) > 0 && string(residual) != "null" {
		if err := json.Unmarshal(residual, &doc); err != nil {
			return nil, fmt.Errorf("taskstate: r1 metadata_json residual is not a JSON object: %w", err)
		}
	}
	overlay := map[string]any{
		"task_id":       f.ID,
		"status":        f.Status,
		"title":         f.Title,
		"spec":          f.Description, // protocol document key for the row's description
		"task_kind":     f.TaskKind,
		"team_id":       f.TeamID,
		"main_task_id":  f.MainTaskID,
		"submission_id": f.SubmissionID,
	}
	for k, v := range overlay {
		if v != "" {
			doc[k] = v
		}
	}
	return json.Marshal(doc)
}

func (b *r1TaskStateBackend) claims() taskforge.Claims {
	return taskforge.Claims{
		ActorType: taskforge.ActorSystem,
		ActorID:   "controller-task-state",
		Audience:  b.audience,
		IssuedAt:  time.Now().Unix(),
	}
}

// taskIDFromKey extracts the task id from the protocol meta key form
// teams/{storageTeam}/shared/tasks/{id}/meta.json (the only key form the
// protocol handlers pass to the backend).
func taskIDFromKey(key string) (string, error) {
	if path.Base(key) != "meta.json" {
		return "", fmt.Errorf("taskstate: r1 backend expects a task meta key (.../shared/tasks/{id}/meta.json), got %q", key)
	}
	dir := path.Dir(key)
	id := path.Base(dir)
	// The meta.json directory must sit directly under .../tasks/ so that
	// plan-document keys (.../plans/{id}/meta.json) and truncated keys are
	// rejected instead of parsed into a bogus task id.
	if id == "" || id == "." || path.Base(path.Dir(dir)) != "tasks" {
		return "", fmt.Errorf("taskstate: r1 backend cannot parse task id from key %q", key)
	}
	return id, nil
}

func (b *r1TaskStateBackend) ReadTask(ctx context.Context, key string) ([]byte, string, error) {
	id, err := taskIDFromKey(key)
	if err != nil {
		return nil, "", err
	}
	c := b.client()
	resp, err := c.Do(ctx, b.claims(), http.MethodGet, "/internal/v1/tasks/"+id, nil, nil)
	if err != nil {
		return nil, "", fmt.Errorf("taskstate: r1 read %s: %w", id, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", fmt.Errorf("taskstate: r1 read %s: body: %w", id, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, "", os.ErrNotExist
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("taskstate: r1 read %s: %s: %s", id, resp.Status, strings.TrimSpace(string(body)))
	}
	var row struct {
		MetadataJSON json.RawMessage `json:"metadata_json"`
		r1TypedFields
	}
	if err := json.Unmarshal(body, &row); err != nil {
		return nil, "", fmt.Errorf("taskstate: r1 read %s: decode: %w", id, err)
	}
	data, err := r1ReconstructDocument(row.MetadataJSON, row.r1TypedFields)
	if err != nil {
		return nil, "", fmt.Errorf("taskstate: r1 read %s: %w", id, err)
	}
	return data, strconv.FormatInt(row.Version, 10), nil
}

func (b *r1TaskStateBackend) CommitTaskMeta(ctx context.Context, key string, next []byte, expectedVersion string) error {
	id, err := taskIDFromKey(key)
	if err != nil {
		return err
	}
	headers := http.Header{}
	if expectedVersion != "" {
		// If-Match = the tasks.version token ReadTask returned (base-10 string);
		// the service compares it against the row's current version and answers
		// 409 on mismatch (never a blind write).
		headers.Set("If-Match", expectedVersion)
	}
	c := b.client()
	resp, err := c.DoWithHeaders(ctx, b.claims(), http.MethodPut, "/internal/v1/tasks/"+id+"/meta", nil, next, headers)
	if err != nil {
		return fmt.Errorf("taskstate: r1 commit %s: %w", id, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("taskstate: r1 commit %s: body: %w", id, err)
	}
	switch {
	case resp.StatusCode == http.StatusConflict:
		return ErrTaskVersionConflict
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("taskstate: r1 commit %s: task row not found", id)
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	default:
		return fmt.Errorf("taskstate: r1 commit %s: %s: %s", id, resp.Status, strings.TrimSpace(string(body)))
	}
}

func (b *r1TaskStateBackend) CreateTaskMeta(ctx context.Context, key string, data []byte) error {
	id, err := taskIDFromKey(key)
	if err != nil {
		return err
	}
	// Extract the typed fields from the protocol document; the WHOLE document
	// also goes to metadata_json so the service-side residual is complete no
	// matter which fields it mirrors into typed columns.
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("taskstate: r1 create %s: document is not a JSON object: %w", id, err)
	}
	req := map[string]any{"id": id}
	for rowKey, docKey := range map[string]string{
		"title": "title", "description": "spec", "status": "status",
		"task_kind": "task_kind", "team_id": "team_id",
		"main_task_id": "main_task_id", "submission_id": "submission_id",
		"parent_task_id": "parent_task_id",
	} {
		if v, ok := doc[docKey]; ok {
			if s, isStr := v.(string); isStr && s != "" {
				req[rowKey] = s
			}
		}
	}
	// json.RawMessage (not []byte) keeps the document as embedded JSON;
	// a bare []byte would marshal as a base64 string and corrupt the
	// service-side residual.
	req["metadata_json"] = json.RawMessage(data)
	c := b.client()
	resp, err := c.Do(ctx, b.claims(), http.MethodPost, "/internal/v1/tasks", nil, jsonBody(req))
	if err != nil {
		return fmt.Errorf("taskstate: r1 create %s: %w", id, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("taskstate: r1 create %s: body: %w", id, err)
	}
	switch {
	case resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK:
		return nil
	case resp.StatusCode == http.StatusConflict:
		// create-if-absent: the existing row wins (same sentinel as the file
		// backend's If-None-Match miss).
		return ErrTaskVersionConflict
	default:
		return fmt.Errorf("taskstate: r1 create %s: %s: %s", id, resp.Status, strings.TrimSpace(string(body)))
	}
}

// jsonBody marshals the request map (the client's Do takes raw bytes).
func jsonBody(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// The blob face is byte-identical to the file backend over the same store.
func (b *r1TaskStateBackend) StoreCandidateBlob(ctx context.Context, key string, data []byte) (bool, string, error) {
	return b.blobs.StoreCandidateBlob(ctx, key, data)
}

func (b *r1TaskStateBackend) ReadBlob(ctx context.Context, key string) ([]byte, error) {
	return b.blobs.ReadBlob(ctx, key)
}
