package taskforge

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// API is the R3-3 HTTP surface for the task store. It is intentionally a
// thin transport: the store enforces the transition/lease/version rules;
// this layer only parses JSON, maps errors to status codes, and exposes the
// task/timeline read models. Team/role authorization is still upstream.
type API struct {
	Store *Store
	Token string
}

func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /api/v1/tasks", a.withAuth(a.createTask))
	mux.HandleFunc("GET /api/v1/tasks", a.withAuth(a.listTasks))
	mux.HandleFunc("GET /api/v1/tasks/{id}", a.withAuth(a.getTask))
	mux.HandleFunc("GET /api/v1/tasks/{id}/timeline", a.withAuth(a.listEvents))
	mux.HandleFunc("GET /api/v1/tasks/{id}/artifacts", a.withAuth(a.listArtifacts))
	mux.HandleFunc("POST /api/v1/tasks/{id}/artifacts", a.withAuth(a.addArtifact))
	mux.HandleFunc("GET /api/v1/tasks/{id}/checkpoints", a.withAuth(a.listCheckpoints))
	mux.HandleFunc("POST /api/v1/tasks/{id}/checkpoints", a.withAuth(a.createCheckpoint))
	mux.HandleFunc("GET /api/v1/tasks/{id}/checkpoints/{cid}", a.withAuth(a.getCheckpoint))
	mux.HandleFunc("POST /api/v1/tasks/{id}/checkpoints/{cid}", a.withAuth(a.restoreCheckpoint))
	mux.HandleFunc("POST /api/v1/tasks/{id}", a.withAuth(a.transitionTask))
	mux.HandleFunc("POST /api/v1/projects", a.withAuth(a.createProject))
	mux.HandleFunc("GET /api/v1/projects", a.withAuth(a.listProjects))
	mux.HandleFunc("GET /api/v1/projects/{uid}", a.withAuth(a.getProject))
	mux.HandleFunc("POST /api/v1/projects/{uid}", a.withAuth(a.transitionProject))
	mux.HandleFunc("POST /api/v1/loops", a.withAuth(a.createLoop))
	mux.HandleFunc("GET /api/v1/loops", a.withAuth(a.listLoops))
	mux.HandleFunc("GET /api/v1/loops/{id}", a.withAuth(a.getLoop))
	mux.HandleFunc("GET /api/v1/loops/{id}/occurrences", a.withAuth(a.listLoopOccurrences))
	mux.HandleFunc("POST /api/v1/loops/{id}/occurrences/{oid}", a.withAuth(a.claimOccurrence))
	mux.HandleFunc("GET /api/v1/loops/{id}/iterations", a.withAuth(a.listLoopIterations))
	mux.HandleFunc("POST /api/v1/loops/{id}/iterations", a.withAuth(a.createLoopIteration))
	mux.HandleFunc("POST /api/v1/loops/{id}/iterations/{iid}", a.withAuth(a.finishLoopIteration))
	mux.HandleFunc("POST /api/v1/loops/{id}", a.withAuth(a.loopAction))
	return mux
}

func (a *API) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.Token != "" && r.Header.Get("Authorization") != "Bearer "+a.Token {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "invalid or missing bearer token")
			return
		}
		next(w, r)
	}
}

type createTaskRequest struct {
	ID              string `json:"id"`
	ProjectUID      string `json:"project_uid"`
	ExecutingTeamID string `json:"executing_team_id"`
	Title           string `json:"title"`
	Description     string `json:"description"`
	Priority        int    `json:"priority"`
	ActorType       string `json:"actor_type"`
	ActorID         string `json:"actor_id"`
	RequestID       string `json:"request_id"`
}

func (a *API) createTask(w http.ResponseWriter, r *http.Request) {
	var req createTaskRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON: "+err.Error())
		return
	}
	task, err := a.Store.CreateTask(r.Context(), CreateTaskInput(req))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, task)
}

func (a *API) listTasks(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	tasks, err := a.Store.ListTasks(r.Context(), r.URL.Query().Get("project_uid"), r.URL.Query().Get("status"), limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if tasks == nil {
		tasks = []*Task{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks, "total": len(tasks)})
}

func (a *API) getTask(w http.ResponseWriter, r *http.Request) {
	task, err := a.Store.GetTask(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (a *API) listEvents(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseInt(r.URL.Query().Get("after_seq"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	events, err := a.Store.ListTaskEvents(r.Context(), r.PathValue("id"), after, limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(events))
	for _, event := range events {
		out = append(out, map[string]any{
			"event_id": event.EventID, "seq": event.Seq, "kind": event.Kind,
			"from_status": event.FromStatus, "to_status": event.ToStatus,
			"actor_type": event.ActorType, "actor_id": event.ActorID,
			"payload": event.Payload, "created_at": event.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out, "total": len(out)})
}

type transitionRequest struct {
	ActorType     string `json:"actor_type"`
	ActorID       string `json:"actor_id"`
	ExpectVersion int64  `json:"expect_version"`
	AssigneeType  string `json:"assignee_type"`
	AssigneeID    string `json:"assignee_id"`
	ResultRef     string `json:"result_ref"`
	Reason        string `json:"reason"`
	LeaseID       string `json:"lease_id"`
	RequestID     string `json:"request_id"`
	LeaseTTL      int    `json:"lease_ttl_seconds"`
}

// transitionTask accepts /api/v1/tasks/{id}:action; the Go mux captures the
// whole segment, so the colon is parsed here.
func (a *API) transitionTask(w http.ResponseWriter, r *http.Request) {
	segment := r.PathValue("id")
	id, action, ok := strings.Cut(segment, ":")
	if !ok || id == "" || action == "" {
		writeError(w, http.StatusNotFound, "not_found", "use /api/v1/tasks/{id}:prepare|assign|claim|submit|accept|reject|block|cancel")
		return
	}
	var req transitionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		// An empty body is valid for actions without fields.
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON: "+err.Error())
		return
	}
	input := TransitionInput{
		TaskID: id, Action: action, ActorType: req.ActorType, ActorID: req.ActorID,
		ExpectVersion: req.ExpectVersion, AssigneeType: req.AssigneeType,
		AssigneeID: req.AssigneeID, ResultRef: req.ResultRef, Reason: req.Reason,
		LeaseID: req.LeaseID, RequestID: req.RequestID,
	}
	if req.LeaseTTL > 0 {
		input.LeaseTTL = time.Duration(req.LeaseTTL) * time.Second
	}
	task, err := a.Store.Transition(r.Context(), input)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

type createProjectRequest struct {
	ProjectUID  string `json:"project_uid"`
	ProjectKey  string `json:"project_key"`
	OwnerScope  string `json:"owner_scope"`
	OwnerTeamID string `json:"owner_team_id"`
	Name        string `json:"name"`
	OwnerType   string `json:"owner_type"`
	OwnerID     string `json:"owner_id"`
	ActorType   string `json:"actor_type"`
	ActorID     string `json:"actor_id"`
	RequestID   string `json:"request_id"`
}

func (a *API) createProject(w http.ResponseWriter, r *http.Request) {
	var req createProjectRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON: "+err.Error())
		return
	}
	project, err := a.Store.CreateProject(r.Context(), CreateProjectInput{
		UID: req.ProjectUID, Key: req.ProjectKey, OwnerScope: req.OwnerScope,
		OwnerTeamID: req.OwnerTeamID, Name: req.Name, OwnerType: req.OwnerType,
		OwnerID: req.OwnerID, ActorType: req.ActorType, ActorID: req.ActorID,
		RequestID: req.RequestID,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, project)
}

func (a *API) getProject(w http.ResponseWriter, r *http.Request) {
	project, err := a.Store.GetProject(r.Context(), r.PathValue("uid"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, project)
}

func (a *API) listProjects(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	projects, err := a.Store.ListProjects(r.Context(), r.URL.Query().Get("owner_team_id"), r.URL.Query().Get("status"), limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if projects == nil {
		projects = []*Project{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": projects, "total": len(projects)})
}

type projectActionRequest struct {
	ActorType string `json:"actor_type"`
	ActorID   string `json:"actor_id"`
	RequestID string `json:"request_id"`
}

func (a *API) transitionProject(w http.ResponseWriter, r *http.Request) {
	segment := r.PathValue("uid")
	uid, action, ok := strings.Cut(segment, ":")
	if !ok || uid == "" || action == "" {
		writeError(w, http.StatusNotFound, "not_found", "use /api/v1/projects/{uid}:pause|resume|complete|cancel")
		return
	}
	var req projectActionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON: "+err.Error())
		return
	}
	project, err := a.Store.TransitionProject(r.Context(), uid, action, req.ActorType, req.ActorID, req.RequestID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, project)
}

type addArtifactRequest struct {
	Name        string `json:"name"`
	ObjectKey   string `json:"object_key"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	ActorType   string `json:"actor_type"`
	ActorID     string `json:"actor_id"`
	RequestID   string `json:"request_id"`
}

func (a *API) addArtifact(w http.ResponseWriter, r *http.Request) {
	var req addArtifactRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON: "+err.Error())
		return
	}
	artifact, err := a.Store.AddArtifact(r.Context(), AddArtifactInput{
		TaskID: r.PathValue("id"), Name: req.Name, ObjectKey: req.ObjectKey,
		SHA256: req.SHA256, Size: req.Size, ContentType: req.ContentType,
		ActorType: req.ActorType, ActorID: req.ActorID, RequestID: req.RequestID,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, artifact)
}

func (a *API) listArtifacts(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	artifacts, err := a.Store.ListArtifacts(r.Context(), r.PathValue("id"), limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if artifacts == nil {
		artifacts = []*Artifact{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"artifacts": artifacts, "total": len(artifacts)})
}

type checkpointRequest struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	ActorType string `json:"actor_type"`
	ActorID   string `json:"actor_id"`
	RequestID string `json:"request_id"`
	DryRun    bool   `json:"dry_run"`
}

func (a *API) createCheckpoint(w http.ResponseWriter, r *http.Request) {
	var req checkpointRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON: "+err.Error())
		return
	}
	checkpoint, err := a.Store.CreateCheckpoint(r.Context(), r.PathValue("id"), req.Kind, req.Name, req.ActorType, req.ActorID, req.RequestID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, checkpoint)
}

func (a *API) listCheckpoints(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	checkpoints, err := a.Store.ListCheckpoints(r.Context(), r.PathValue("id"), limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if checkpoints == nil {
		checkpoints = []*Checkpoint{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"checkpoints": checkpoints, "total": len(checkpoints)})
}

func (a *API) getCheckpoint(w http.ResponseWriter, r *http.Request) {
	checkpoint, err := a.Store.GetCheckpoint(r.Context(), r.PathValue("cid"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if checkpoint.TaskID != r.PathValue("id") {
		writeError(w, http.StatusNotFound, "not_found", "not found")
		return
	}
	writeJSON(w, http.StatusOK, checkpoint)
}

// restoreCheckpoint accepts /tasks/{id}/checkpoints/{cid}:restore; a bare
// {cid} is a 404 to keep the verb explicit.
func (a *API) restoreCheckpoint(w http.ResponseWriter, r *http.Request) {
	cid, action, ok := strings.Cut(r.PathValue("cid"), ":")
	if !ok || action != "restore" || cid == "" {
		writeError(w, http.StatusNotFound, "not_found", "use /checkpoints/{cid}:restore")
		return
	}
	var req checkpointRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON: "+err.Error())
		return
	}
	result, err := a.Store.RestoreCheckpoint(r.Context(), r.PathValue("id"), cid, req.DryRun, req.ActorType, req.ActorID, req.RequestID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

type createLoopRequest struct {
	ID            string          `json:"id"`
	TeamUID       string          `json:"team_uid"`
	ProjectUID    string          `json:"project_uid"`
	Name          string          `json:"name"`
	Goal          string          `json:"goal"`
	Trigger       json.RawMessage `json:"trigger"`
	MaxIterations int             `json:"max_iterations"`
	MinInterval   int             `json:"min_interval_seconds"`
	MaxInterval   int             `json:"max_interval_seconds"`
	ActorType     string          `json:"actor_type"`
	ActorID       string          `json:"actor_id"`
	RequestID     string          `json:"request_id"`
}

func (a *API) createLoop(w http.ResponseWriter, r *http.Request) {
	var req createLoopRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON: "+err.Error())
		return
	}
	loop, err := a.Store.CreateLoop(r.Context(), CreateLoopInput(req))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, loop)
}

func (a *API) getLoop(w http.ResponseWriter, r *http.Request) {
	loop, err := a.Store.GetLoop(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, loop)
}

func (a *API) listLoops(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	loops, err := a.Store.ListLoops(r.Context(), r.URL.Query().Get("project_uid"), r.URL.Query().Get("status"), limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if loops == nil {
		loops = []*Loop{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"loops": loops, "total": len(loops)})
}

func (a *API) listLoopOccurrences(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	occurrences, err := a.Store.ListLoopOccurrences(r.Context(), r.PathValue("id"), limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if occurrences == nil {
		occurrences = []*LoopOccurrence{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"occurrences": occurrences, "total": len(occurrences)})
}

type loopActionRequest struct {
	ActorType string `json:"actor_type"`
	ActorID   string `json:"actor_id"`
	RequestID string `json:"request_id"`
}

func (a *API) loopAction(w http.ResponseWriter, r *http.Request) {
	id, action, ok := strings.Cut(r.PathValue("id"), ":")
	if !ok || id == "" || action == "" {
		writeError(w, http.StatusNotFound, "not_found", "use /api/v1/loops/{id}:pause|resume|trigger")
		return
	}
	var req loopActionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON: "+err.Error())
		return
	}
	if action == "trigger" {
		occurrence, err := a.Store.TriggerLoop(r.Context(), id)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, occurrence)
		return
	}
	loop, err := a.Store.SetLoopStatus(r.Context(), id, action, req.ActorType, req.ActorID, req.RequestID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, loop)
}

type claimOccurrenceRequest struct {
	HolderType string `json:"holder_type"`
	HolderID   string `json:"holder_id"`
	LeaseTTL   int    `json:"lease_ttl_seconds"`
}

func (a *API) claimOccurrence(w http.ResponseWriter, r *http.Request) {
	oid, action, ok := strings.Cut(r.PathValue("oid"), ":")
	if !ok || action != "claim" || oid == "" {
		writeError(w, http.StatusNotFound, "not_found", "use /occurrences/{oid}:claim")
		return
	}
	var req claimOccurrenceRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON: "+err.Error())
		return
	}
	occurrence, err := a.Store.ClaimLoopOccurrence(r.Context(), r.PathValue("id"), oid, req.HolderType, req.HolderID, time.Duration(req.LeaseTTL)*time.Second)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, occurrence)
}

type createIterationRequest struct {
	OccurrenceID string `json:"occurrence_id"`
	ExecutorType string `json:"executor_type"`
	ExecutorID   string `json:"executor_id"`
	CriticType   string `json:"critic_type"`
	CriticID     string `json:"critic_id"`
	ActorType    string `json:"actor_type"`
	ActorID      string `json:"actor_id"`
	RequestID    string `json:"request_id"`
}

func (a *API) createLoopIteration(w http.ResponseWriter, r *http.Request) {
	var req createIterationRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON: "+err.Error())
		return
	}
	iteration, err := a.Store.CreateLoopIteration(r.Context(), CreateIterationInput{
		LoopID: r.PathValue("id"), OccurrenceID: req.OccurrenceID,
		ExecutorType: req.ExecutorType, ExecutorID: req.ExecutorID,
		CriticType: req.CriticType, CriticID: req.CriticID,
		ActorType: req.ActorType, ActorID: req.ActorID, RequestID: req.RequestID,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, iteration)
}

func (a *API) listLoopIterations(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	iterations, err := a.Store.ListLoopIterations(r.Context(), r.PathValue("id"), limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if iterations == nil {
		iterations = []*LoopIteration{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"iterations": iterations, "total": len(iterations)})
}

type finishIterationRequest struct {
	ReviewVerdict string `json:"review_verdict"`
	NextAction    string `json:"next_action"`
	Summary       string `json:"summary"`
}

func (a *API) finishLoopIteration(w http.ResponseWriter, r *http.Request) {
	iid, action, ok := strings.Cut(r.PathValue("iid"), ":")
	if !ok || action != "finish" || iid == "" {
		writeError(w, http.StatusNotFound, "not_found", "use /iterations/{iid}:finish")
		return
	}
	var req finishIterationRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON: "+err.Error())
		return
	}
	iteration, err := a.Store.FinishLoopIteration(r.Context(), r.PathValue("id"), iid, req.ReviewVerdict, req.NextAction, req.Summary)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, iteration)
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, ErrConflict):
		writeError(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, ErrActorNotAllowed):
		writeError(w, http.StatusForbidden, "forbidden", err.Error())
	case errors.Is(err, ErrInvalidTransition), errors.Is(err, ErrVersionConflict),
		errors.Is(err, ErrLeaseRequired), errors.Is(err, ErrLeaseExpired),
		errors.Is(err, ErrLeaseMismatch), errors.Is(err, ErrNotAssignee),
		errors.Is(err, ErrProjectInactive), errors.Is(err, ErrCompletionGate):
		writeError(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, ErrAssigneeRequired), errors.Is(err, ErrResultRequired), errors.Is(err, ErrReasonRequired),
		errors.Is(err, ErrInvalidRequest):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
	}
}

type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	var body errorBody
	body.Error.Code = code
	body.Error.Message = message
	writeJSON(w, status, body)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
