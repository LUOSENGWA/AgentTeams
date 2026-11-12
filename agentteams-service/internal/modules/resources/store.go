package resources

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/adapter"
)

// ErrNotFound is the repository-level "no live row" signal (mirrors the
// controller's NotFound → 404 mapping).
var ErrNotFound = errors.New("resources: worker not found")

// workerColumns is the SELECT column list (47 columns, 58 §4.1 order).
const workerColumns = `name, worker_name, team_slug, model, model_provider, subagent_model,
	llm_stream_first_content_timeout, llm_stream_idle_timeout, llm_max_retries,
	llm_backoff_base, llm_backoff_cap, llm_max_concurrent, llm_max_qpm,
	llm_rate_limit_pause, llm_rate_limit_jitter, llm_acquire_timeout,
	runtime, image, identity, soul, agents,
	skills_json, remote_skills_json, mcp_servers_json, package_ref, expose_json,
	channel_policy_json, resources_json, env_json,
	container_managed, desired_state, observed_phase, observed_container_state,
	matrix_user_id, room_id, last_active_at, agent_status, running_task_count,
	last_run_at, last_finish_at, message,
	generation, spec_hash, version, created_at, updated_at, deleted_at`

// WorkerRow is one live row of res.workers.
type WorkerRow struct {
	Name                         string
	WorkerName                   *string
	TeamSlug                     *string
	Model                        *string
	ModelProvider                *string
	SubagentModel                *string
	LlmStreamFirstContentTimeout *string
	LlmStreamIdleTimeout         *string
	LlmMaxRetries                *string
	LlmBackoffBase               *string
	LlmBackoffCap                *string
	LlmMaxConcurrent             *string
	LlmMaxQpm                    *string
	LlmRateLimitPause            *string
	LlmRateLimitJitter           *string
	LlmAcquireTimeout            *string
	Runtime                      *string
	Image                        *string
	Identity                     *string
	Soul                         *string
	Agents                       *string
	SkillsJSON                   *string
	RemoteSkillsJSON             *string
	MCPServersJSON               *string
	PackageRef                   *string
	ExposeJSON                   *string
	ChannelPolicyJSON            *string
	ResourcesJSON                *string
	EnvJSON                      *string
	ContainerManaged             bool
	DesiredState                 *string
	Phase                        string  // observed_phase
	ContainerState               *string // observed_container_state
	MatrixUserID                 *string
	RoomID                       *string
	LastActiveAt                 *time.Time
	AgentStatus                  *string
	RunningTaskCount             *int
	LastRunAt                    *time.Time
	LastFinishAt                 *time.Time
	Message                      *string
	Generation                   int64
	SpecHash                     string
	Version                      int64
	CreatedAt                    time.Time
	UpdatedAt                    time.Time
	DeletedAt                    *time.Time
}

// Store is the res.workers repository.
type Store interface {
	// Get returns the live row for name (soft-deleted rows are not found).
	Get(ctx context.Context, name string) (*WorkerRow, error)
	// List returns all live rows in name-ascending order.
	List(ctx context.Context) ([]*WorkerRow, error)
	// InsertWithOutbox inserts one new worker row AND enqueues the
	// outbox event on the same transaction (58 §4.2). A duplicate name
	// is an error (the handler maps it to 409).
	InsertWithOutbox(ctx context.Context, row *WorkerRow, eventID, idemKey, eventType string, payload []byte) error
	// InsertFromSpec best-effort creates a row from a controller spec
	// (get-by-name found the worker upstream but the row is missing).
	InsertFromSpec(ctx context.Context, name string, spec *adapter.SpecSnapshot, specHash string) error
	// UpsertFromResponse merges a proxied PUT response into the row
	// (write-through, 58 §1.5): generation+1, spec_hash recomputed.
	// trusted=true means the response carries the full spec (admin/
	// manager caller); scoped responses must not overwrite the JSON
	// collections.
	UpsertFromResponse(ctx context.Context, name string, resp *WorkerResponse, trusted bool) error
	// RefreshSpec replaces the spec columns from an authoritative
	// controller spec (lazy refresh on get-by-name), generation+1.
	RefreshSpec(ctx context.Context, name string, spec *adapter.SpecSnapshot, specHash string) error
	// SoftDelete marks the row deleted (kept for audit/idempotency).
	SoftDelete(ctx context.Context, name string) error
	// ApplyStatus merges one observed-state report; it returns false when
	// the report was dropped (unknown worker, soft-deleted, or
	// report.generation < row.generation — out-of-order guard).
	ApplyStatus(ctx context.Context, report *adapter.StatusReport) (bool, error)
	// TeamSlug returns the row's team slug for authz ("" when unknown).
	TeamSlug(ctx context.Context, name string) (string, error)
	Ping(ctx context.Context) error
}

// MySQL is the res.workers store.
type MySQL struct{ db *sql.DB }

// NewMySQL builds the res.workers store.
func NewMySQL(db *sql.DB) *MySQL { return &MySQL{db: db} }

func (s *MySQL) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func scanRow(row interface{ Scan(...any) error }) (*WorkerRow, error) {
	var r WorkerRow
	err := row.Scan(&r.Name, &r.WorkerName, &r.TeamSlug, &r.Model, &r.ModelProvider,
		&r.SubagentModel, &r.LlmStreamFirstContentTimeout, &r.LlmStreamIdleTimeout,
		&r.LlmMaxRetries, &r.LlmBackoffBase, &r.LlmBackoffCap, &r.LlmMaxConcurrent,
		&r.LlmMaxQpm, &r.LlmRateLimitPause, &r.LlmRateLimitJitter, &r.LlmAcquireTimeout,
		&r.Runtime, &r.Image, &r.Identity, &r.Soul, &r.Agents,
		&r.SkillsJSON, &r.RemoteSkillsJSON, &r.MCPServersJSON, &r.PackageRef, &r.ExposeJSON,
		&r.ChannelPolicyJSON, &r.ResourcesJSON, &r.EnvJSON,
		&r.ContainerManaged, &r.DesiredState, &r.Phase, &r.ContainerState,
		&r.MatrixUserID, &r.RoomID, &r.LastActiveAt, &r.AgentStatus, &r.RunningTaskCount,
		&r.LastRunAt, &r.LastFinishAt, &r.Message,
		&r.Generation, &r.SpecHash, &r.Version, &r.CreatedAt, &r.UpdatedAt, &r.DeletedAt)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *MySQL) Get(ctx context.Context, name string) (*WorkerRow, error) {
	row := s.db.QueryRowContext(ctx,
		"SELECT "+workerColumns+" FROM workers WHERE name = ? AND deleted_at IS NULL", name)
	r, err := scanRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (s *MySQL) List(ctx context.Context) ([]*WorkerRow, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+workerColumns+" FROM workers WHERE deleted_at IS NULL ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*WorkerRow
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// InsertWithOutbox does the create: workers row + ops.outbox event in one
// transaction on the res pool (the ops table is schema-qualified, 58 §4.2).
func (s *MySQL) InsertWithOutbox(ctx context.Context, row *WorkerRow, eventID, idemKey, eventType string, payload []byte) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO workers
			(name, worker_name, team_slug, model, model_provider, subagent_model,
			 llm_stream_first_content_timeout, llm_stream_idle_timeout, llm_max_retries,
			 llm_backoff_base, llm_backoff_cap, llm_max_concurrent, llm_max_qpm,
			 llm_rate_limit_pause, llm_rate_limit_jitter, llm_acquire_timeout,
			 runtime, image, identity, soul, agents,
			 skills_json, remote_skills_json, mcp_servers_json, package_ref, expose_json,
			 channel_policy_json, resources_json, env_json,
			 container_managed, desired_state, generation, spec_hash, version,
			 created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1,1,NOW(6),NOW(6))`,
		row.Name, row.WorkerName, row.TeamSlug, row.Model, row.ModelProvider, row.SubagentModel,
		row.LlmStreamFirstContentTimeout, row.LlmStreamIdleTimeout, row.LlmMaxRetries,
		row.LlmBackoffBase, row.LlmBackoffCap, row.LlmMaxConcurrent, row.LlmMaxQpm,
		row.LlmRateLimitPause, row.LlmRateLimitJitter, row.LlmAcquireTimeout,
		row.Runtime, row.Image, row.Identity, row.Soul, row.Agents,
		row.SkillsJSON, row.RemoteSkillsJSON, row.MCPServersJSON, row.PackageRef, row.ExposeJSON,
		row.ChannelPolicyJSON, row.ResourcesJSON, row.EnvJSON,
		row.ContainerManaged, row.DesiredState, row.Generation, row.SpecHash); err != nil {
		return fmt.Errorf("insert worker %q: %w", row.Name, err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO ops.outbox
			(event_id, idem_key, worker_name, generation, event_type, payload_json, status, attempts, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, 'pending', 0, NOW(6), NOW(6))`,
		eventID, idemKey, row.Name, row.Generation, eventType, payload); err != nil {
		return fmt.Errorf("outbox %s for %q: %w", eventType, row.Name, err)
	}
	return tx.Commit()
}

func (s *MySQL) InsertFromSpec(ctx context.Context, name string, spec *adapter.SpecSnapshot, specHash string) error {
	row := rowFromSpec(name, spec, specHash, 1)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO workers
			(name, worker_name, model, model_provider, subagent_model,
			 llm_stream_first_content_timeout, llm_stream_idle_timeout, llm_max_retries,
			 llm_backoff_base, llm_backoff_cap, llm_max_concurrent, llm_max_qpm,
			 llm_rate_limit_pause, llm_rate_limit_jitter, llm_acquire_timeout,
			 runtime, image, identity, soul, agents,
			 skills_json, remote_skills_json, mcp_servers_json, package_ref, expose_json,
			 channel_policy_json, resources_json, env_json,
			 container_managed, desired_state, generation, spec_hash, version,
			 created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1,1,NOW(6),NOW(6))
		 ON DUPLICATE KEY UPDATE name = name`,
		row.Name, row.WorkerName, row.Model, row.ModelProvider, row.SubagentModel,
		row.LlmStreamFirstContentTimeout, row.LlmStreamIdleTimeout, row.LlmMaxRetries,
		row.LlmBackoffBase, row.LlmBackoffCap, row.LlmMaxConcurrent, row.LlmMaxQpm,
		row.LlmRateLimitPause, row.LlmRateLimitJitter, row.LlmAcquireTimeout,
		row.Runtime, row.Image, row.Identity, row.Soul, row.Agents,
		row.SkillsJSON, row.RemoteSkillsJSON, row.MCPServersJSON, row.PackageRef, row.ExposeJSON,
		row.ChannelPolicyJSON, row.ResourcesJSON, row.EnvJSON,
		row.ContainerManaged, row.DesiredState, row.Generation, row.SpecHash)
	return err
}

// UpsertFromResponse implements the D110 write-through merge (58 §1.5):
// only response-carried spec fields are updated; JSON collections only
// when trusted (full-spec response); spec_hash = hash of the merged
// snapshot; generation = row+1 (1 for a fresh row).
func (s *MySQL) UpsertFromResponse(ctx context.Context, name string, resp *WorkerResponse, trusted bool) error {
	row, err := s.Get(ctx, name)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}

	// Start from the stored spec (or an empty snapshot for a new row).
	if row != nil {
		spec := specFromRow(row)
		applyResponseToSpec(&spec, resp, trusted)
		_, err = s.db.ExecContext(ctx, `
			UPDATE workers SET
			 worker_name = ?, team_slug = ?, model = ?, model_provider = ?, subagent_model = ?,
			 llm_stream_first_content_timeout = ?, llm_stream_idle_timeout = ?, llm_max_retries = ?,
			 llm_backoff_base = ?, llm_backoff_cap = ?, llm_max_concurrent = ?, llm_max_qpm = ?,
			 llm_rate_limit_pause = ?, llm_rate_limit_jitter = ?, llm_acquire_timeout = ?,
			 runtime = ?, image = ?, identity = ?, soul = ?, agents = ?,
			 skills_json = ?, remote_skills_json = ?, mcp_servers_json = ?, package_ref = ?, expose_json = ?,
			 channel_policy_json = ?, resources_json = ?, env_json = ?,
			 container_managed = ?, desired_state = ?,
			 generation = ?, spec_hash = ?, updated_at = NOW(6)
			 WHERE name = ? AND deleted_at IS NULL`,
			strPtrOrNil(spec.WorkerName), strPtrOrNil(resp.Team), strPtrOrNil(spec.Model), strPtrOrNil(spec.ModelProvider), strPtrOrNil(spec.SubagentModel),
			strPtrOrNil(spec.LlmStreamFirstContentTimeout), strPtrOrNil(spec.LlmStreamIdleTimeout), strPtrOrNil(spec.LlmMaxRetries),
			strPtrOrNil(spec.LlmBackoffBase), strPtrOrNil(spec.LlmBackoffCap), strPtrOrNil(spec.LlmMaxConcurrent), strPtrOrNil(spec.LlmMaxQpm),
			strPtrOrNil(spec.LlmRateLimitPause), strPtrOrNil(spec.LlmRateLimitJitter), strPtrOrNil(spec.LlmAcquireTimeout),
			strPtrOrNil(spec.Runtime), strPtrOrNil(spec.Image), strPtrOrNil(spec.Identity), strPtrOrNil(spec.Soul), strPtrOrNil(spec.Agents),
			marshalOr(spec.Skills), marshalOr(spec.RemoteSkills), marshalOr(spec.McpServers),
			strPtrOrNil(spec.Package), marshalOr(spec.Expose),
			marshalPtrOr(spec.ChannelPolicy), marshalPtrOr(spec.Resources),
			marshalOr(spec.Env),
			spec.ContainerManaged, strPtrOrNil(spec.State),
			row.Generation+1, spec.Hash(), name)
		if err != nil {
			return err
		}
		return nil
	}

	// No row yet: the PUT created the worker upstream; store what the
	// response carries (JSON collections only when trusted — a scoped
	// response carries subsets, and the next lazy refresh will fill the
	// full spec).
	spec := adapter.SpecSnapshot{ContainerManaged: true}
	applyResponseToSpec(&spec, resp, trusted)
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO workers
			(name, worker_name, team_slug, model, model_provider, subagent_model,
			 llm_stream_first_content_timeout, llm_stream_idle_timeout, llm_max_retries,
			 llm_backoff_base, llm_backoff_cap, llm_max_concurrent, llm_max_qpm,
			 llm_rate_limit_pause, llm_rate_limit_jitter, llm_acquire_timeout,
			 runtime, image, identity, soul, agents,
			 skills_json, remote_skills_json, mcp_servers_json, package_ref, expose_json,
			 channel_policy_json, resources_json, env_json,
			 container_managed, desired_state, generation, spec_hash, version,
			 created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1,1,NOW(6),NOW(6))`,
		name, strPtrOrNil(spec.WorkerName), strPtrOrNil(resp.Team), strPtrOrNil(spec.Model), strPtrOrNil(spec.ModelProvider), strPtrOrNil(spec.SubagentModel),
		strPtrOrNil(spec.LlmStreamFirstContentTimeout), strPtrOrNil(spec.LlmStreamIdleTimeout), strPtrOrNil(spec.LlmMaxRetries),
		strPtrOrNil(spec.LlmBackoffBase), strPtrOrNil(spec.LlmBackoffCap), strPtrOrNil(spec.LlmMaxConcurrent), strPtrOrNil(spec.LlmMaxQpm),
		strPtrOrNil(spec.LlmRateLimitPause), strPtrOrNil(spec.LlmRateLimitJitter), strPtrOrNil(spec.LlmAcquireTimeout),
		strPtrOrNil(spec.Runtime), strPtrOrNil(spec.Image), strPtrOrNil(spec.Identity), strPtrOrNil(spec.Soul), strPtrOrNil(spec.Agents),
		marshalOr(spec.Skills), marshalOr(spec.RemoteSkills), marshalOr(spec.McpServers),
		strPtrOrNil(spec.Package), marshalOr(spec.Expose),
		marshalPtrOr(spec.ChannelPolicy), marshalPtrOr(spec.Resources),
		marshalOr(spec.Env),
		spec.ContainerManaged, strPtrOrNil(spec.State))
	if err != nil {
		return fmt.Errorf("write-through insert %q: %w", name, err)
	}
	return nil
}

func (s *MySQL) RefreshSpec(ctx context.Context, name string, spec *adapter.SpecSnapshot, specHash string) error {
	row, err := s.Get(ctx, name)
	if errors.Is(err, ErrNotFound) {
		// Row missing but the controller knows the worker: best-effort row.
		return s.InsertFromSpec(ctx, name, spec, specHash)
	}
	if err != nil {
		return err
	}
	if specHash == "" {
		specHash = spec.Hash()
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE workers SET
		 worker_name = ?, model = ?, model_provider = ?, subagent_model = ?,
		 llm_stream_first_content_timeout = ?, llm_stream_idle_timeout = ?, llm_max_retries = ?,
		 llm_backoff_base = ?, llm_backoff_cap = ?, llm_max_concurrent = ?, llm_max_qpm = ?,
		 llm_rate_limit_pause = ?, llm_rate_limit_jitter = ?, llm_acquire_timeout = ?,
		 runtime = ?, image = ?, identity = ?, soul = ?, agents = ?,
		 skills_json = ?, remote_skills_json = ?, mcp_servers_json = ?, package_ref = ?, expose_json = ?,
		 channel_policy_json = ?, resources_json = ?, env_json = ?,
		 container_managed = ?, desired_state = ?,
		 generation = ?, spec_hash = ?, updated_at = NOW(6)
		 WHERE name = ? AND deleted_at IS NULL`,
		strPtrOrNil(spec.WorkerName), strPtrOrNil(spec.Model), strPtrOrNil(spec.ModelProvider), strPtrOrNil(spec.SubagentModel),
		strPtrOrNil(spec.LlmStreamFirstContentTimeout), strPtrOrNil(spec.LlmStreamIdleTimeout), strPtrOrNil(spec.LlmMaxRetries),
		strPtrOrNil(spec.LlmBackoffBase), strPtrOrNil(spec.LlmBackoffCap), strPtrOrNil(spec.LlmMaxConcurrent), strPtrOrNil(spec.LlmMaxQpm),
		strPtrOrNil(spec.LlmRateLimitPause), strPtrOrNil(spec.LlmRateLimitJitter), strPtrOrNil(spec.LlmAcquireTimeout),
		strPtrOrNil(spec.Runtime), strPtrOrNil(spec.Image), strPtrOrNil(spec.Identity), strPtrOrNil(spec.Soul), strPtrOrNil(spec.Agents),
		marshalOr(spec.Skills), marshalOr(spec.RemoteSkills), marshalOr(spec.McpServers),
		strPtrOrNil(spec.Package), marshalOr(spec.Expose),
		marshalPtrOr(spec.ChannelPolicy), marshalPtrOr(spec.Resources),
		marshalOr(spec.Env),
		spec.ContainerManaged, strPtrOrNil(spec.State),
		row.Generation+1, specHash, name)
	return err
}

func (s *MySQL) SoftDelete(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx,
		"UPDATE workers SET deleted_at = NOW(6), version = version + 1, updated_at = NOW(6) WHERE name = ? AND deleted_at IS NULL",
		name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *MySQL) ApplyStatus(ctx context.Context, report *adapter.StatusReport) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE workers SET
		 observed_phase = ?,
		 observed_container_state = ?,
		 matrix_user_id = ?,
		 room_id = ?,
		 last_active_at = ?,
		 agent_status = ?,
		 running_task_count = ?,
		 last_run_at = ?,
		 last_finish_at = ?,
		 message = ?,
		 team_slug = IFNULL(?, team_slug),
		 updated_at = NOW(6)
		 WHERE name = ? AND deleted_at IS NULL AND ? >= generation`,
		report.Phase, strPtrOrNil(report.ContainerState), strPtrOrNil(report.MatrixUserID),
		strPtrOrNil(report.RoomID), parseStatusTime(report.LastActiveAt),
		strPtrOrNil(report.AgentStatus), report.RunningTaskCount,
		parseStatusTime(report.LastRunAt), parseStatusTime(report.LastFinishAt),
		strPtrOrNil(report.Message), strPtrOrNil(report.TeamSlug),
		report.Name, report.Generation)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (s *MySQL) TeamSlug(ctx context.Context, name string) (string, error) {
	row := s.db.QueryRowContext(ctx,
		"SELECT team_slug FROM workers WHERE name = ? AND deleted_at IS NULL", name)
	var slug *string
	if err := row.Scan(&slug); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	if slug == nil {
		return "", nil
	}
	return *slug, nil
}

// --- spec ↔ row mapping ---

// rowFromSpec builds a full row skeleton from an authoritative spec.
func rowFromSpec(name string, spec *adapter.SpecSnapshot, specHash string, generation int64) *WorkerRow {
	return &WorkerRow{
		Name:                         name,
		WorkerName:                   strPtrOrNil(spec.WorkerName),
		Model:                        strPtrOrNil(spec.Model),
		ModelProvider:                strPtrOrNil(spec.ModelProvider),
		SubagentModel:                strPtrOrNil(spec.SubagentModel),
		LlmStreamFirstContentTimeout: strPtrOrNil(spec.LlmStreamFirstContentTimeout),
		LlmStreamIdleTimeout:         strPtrOrNil(spec.LlmStreamIdleTimeout),
		LlmMaxRetries:                strPtrOrNil(spec.LlmMaxRetries),
		LlmBackoffBase:               strPtrOrNil(spec.LlmBackoffBase),
		LlmBackoffCap:                strPtrOrNil(spec.LlmBackoffCap),
		LlmMaxConcurrent:             strPtrOrNil(spec.LlmMaxConcurrent),
		LlmMaxQpm:                    strPtrOrNil(spec.LlmMaxQpm),
		LlmRateLimitPause:            strPtrOrNil(spec.LlmRateLimitPause),
		LlmRateLimitJitter:           strPtrOrNil(spec.LlmRateLimitJitter),
		LlmAcquireTimeout:            strPtrOrNil(spec.LlmAcquireTimeout),
		Runtime:                      strPtrOrNil(spec.Runtime),
		Image:                        strPtrOrNil(spec.Image),
		Identity:                     strPtrOrNil(spec.Identity),
		Soul:                         strPtrOrNil(spec.Soul),
		Agents:                       strPtrOrNil(spec.Agents),
		SkillsJSON:                   marshalOr(spec.Skills),
		RemoteSkillsJSON:             marshalOr(spec.RemoteSkills),
		MCPServersJSON:               marshalOr(spec.McpServers),
		PackageRef:                   strPtrOrNil(spec.Package),
		ExposeJSON:                   marshalOr(spec.Expose),
		ChannelPolicyJSON:            marshalPtrOr(spec.ChannelPolicy),
		ResourcesJSON:                marshalPtrOr(spec.Resources),
		EnvJSON:                      marshalOr(spec.Env),
		ContainerManaged:             spec.ContainerManaged,
		DesiredState:                 strPtrOrNil(spec.State),
		Generation:                   generation,
		SpecHash:                     specHash,
	}
}

// specFromRow rebuilds the canonical snapshot from stored columns.
func specFromRow(r *WorkerRow) adapter.SpecSnapshot {
	spec := adapter.SpecSnapshot{
		WorkerName:                   deref(r.WorkerName),
		Model:                        deref(r.Model),
		ModelProvider:                deref(r.ModelProvider),
		SubagentModel:                deref(r.SubagentModel),
		LlmStreamFirstContentTimeout: deref(r.LlmStreamFirstContentTimeout),
		LlmStreamIdleTimeout:         deref(r.LlmStreamIdleTimeout),
		LlmMaxRetries:                deref(r.LlmMaxRetries),
		LlmBackoffBase:               deref(r.LlmBackoffBase),
		LlmBackoffCap:                deref(r.LlmBackoffCap),
		LlmMaxConcurrent:             deref(r.LlmMaxConcurrent),
		LlmMaxQpm:                    deref(r.LlmMaxQpm),
		LlmRateLimitPause:            deref(r.LlmRateLimitPause),
		LlmRateLimitJitter:           deref(r.LlmRateLimitJitter),
		LlmAcquireTimeout:            deref(r.LlmAcquireTimeout),
		Runtime:                      deref(r.Runtime),
		Image:                        deref(r.Image),
		Identity:                     deref(r.Identity),
		Soul:                         deref(r.Soul),
		Agents:                       deref(r.Agents),
		Package:                      deref(r.PackageRef),
		ContainerManaged:             r.ContainerManaged,
		State:                        deref(r.DesiredState),
	}
	unmarshalJSON(r.SkillsJSON, &spec.Skills)
	unmarshalJSON(r.RemoteSkillsJSON, &spec.RemoteSkills)
	unmarshalJSON(r.MCPServersJSON, &spec.McpServers)
	unmarshalJSON(r.ExposeJSON, &spec.Expose)
	unmarshalJSON(r.ChannelPolicyJSON, &spec.ChannelPolicy)
	unmarshalJSON(r.ResourcesJSON, &spec.Resources)
	unmarshalJSON(r.EnvJSON, &spec.Env)
	return spec
}

// applyResponseToSpec merges the non-empty fields of a proxied PUT
// response into the snapshot. Collections are only taken from the
// response when trusted (a scoped human response carries a SUBSET of
// skills/mcp — overwriting would corrupt the stored spec).
func applyResponseToSpec(spec *adapter.SpecSnapshot, resp *WorkerResponse, trusted bool) {
	if resp.WorkerName != "" {
		spec.WorkerName = resp.WorkerName
	}
	if resp.Model != "" {
		spec.Model = resp.Model
	}
	if resp.ModelProvider != "" {
		spec.ModelProvider = resp.ModelProvider
	}
	if resp.SubagentModel != "" {
		spec.SubagentModel = resp.SubagentModel
	}
	if resp.LlmStreamFirstContentTimeout != "" {
		spec.LlmStreamFirstContentTimeout = resp.LlmStreamFirstContentTimeout
	}
	if resp.LlmStreamIdleTimeout != "" {
		spec.LlmStreamIdleTimeout = resp.LlmStreamIdleTimeout
	}
	if resp.LlmMaxRetries != "" {
		spec.LlmMaxRetries = resp.LlmMaxRetries
	}
	if resp.LlmBackoffBase != "" {
		spec.LlmBackoffBase = resp.LlmBackoffBase
	}
	if resp.LlmBackoffCap != "" {
		spec.LlmBackoffCap = resp.LlmBackoffCap
	}
	if resp.LlmMaxConcurrent != "" {
		spec.LlmMaxConcurrent = resp.LlmMaxConcurrent
	}
	if resp.LlmMaxQpm != "" {
		spec.LlmMaxQpm = resp.LlmMaxQpm
	}
	if resp.LlmRateLimitPause != "" {
		spec.LlmRateLimitPause = resp.LlmRateLimitPause
	}
	if resp.LlmRateLimitJitter != "" {
		spec.LlmRateLimitJitter = resp.LlmRateLimitJitter
	}
	if resp.LlmAcquireTimeout != "" {
		spec.LlmAcquireTimeout = resp.LlmAcquireTimeout
	}
	if resp.Runtime != "" {
		spec.Runtime = resp.Runtime
	}
	if resp.Image != "" {
		spec.Image = resp.Image
	}
	if resp.Identity != "" {
		spec.Identity = resp.Identity
	}
	if resp.Soul != "" {
		spec.Soul = resp.Soul
	}
	if resp.Agents != "" {
		spec.Agents = resp.Agents
	}
	if resp.Package != "" {
		spec.Package = resp.Package
	}
	if resp.State != "" {
		spec.State = resp.State
	}
	if trusted {
		if len(resp.Skills) > 0 {
			spec.Skills = resp.Skills
		}
		if len(resp.McpServers) > 0 {
			spec.McpServers = resp.McpServers
		}
		if resp.Env != nil {
			spec.Env = resp.Env
		}
		if resp.ChannelPolicy != nil {
			spec.ChannelPolicy = resp.ChannelPolicy
		}
	}
}

// --- response projection (service-side workerToResponse) ---

// ToResponse projects the row to the public WorkerResponse. Mirrors the
// controller's workerToResponse (R1 gaps: role/backendRuntime/
// exposedPorts always empty — no storage columns).
func (r *WorkerRow) ToResponse() WorkerResponse {
	resp := WorkerResponse{
		EnvEditable:                  true,
		Name:                         r.Name,
		WorkerName:                   deref(r.WorkerName),
		Phase:                        r.Phase,
		ContainerManaged:             r.ContainerManaged,
		Model:                        deref(r.Model),
		ModelProvider:                deref(r.ModelProvider),
		SubagentModel:                deref(r.SubagentModel),
		LlmStreamFirstContentTimeout: deref(r.LlmStreamFirstContentTimeout),
		LlmStreamIdleTimeout:         deref(r.LlmStreamIdleTimeout),
		LlmMaxRetries:                deref(r.LlmMaxRetries),
		LlmBackoffBase:               deref(r.LlmBackoffBase),
		LlmBackoffCap:                deref(r.LlmBackoffCap),
		LlmMaxConcurrent:             deref(r.LlmMaxConcurrent),
		LlmMaxQpm:                    deref(r.LlmMaxQpm),
		LlmRateLimitPause:            deref(r.LlmRateLimitPause),
		LlmRateLimitJitter:           deref(r.LlmRateLimitJitter),
		LlmAcquireTimeout:            deref(r.LlmAcquireTimeout),
		Runtime:                      deref(r.Runtime),
		RuntimeDeprecated:            strings.EqualFold(deref(r.Runtime), "copaw"),
		Image:                        deref(r.Image),
		Identity:                     deref(r.Identity),
		Soul:                         deref(r.Soul),
		Agents:                       deref(r.Agents),
		Package:                      deref(r.PackageRef),
		ContainerState:               deref(r.ContainerState),
		MatrixUserID:                 deref(r.MatrixUserID),
		RoomID:                       deref(r.RoomID),
		Message:                      deref(r.Message),
		AgentStatus:                  deref(r.AgentStatus),
		LastActiveAt:                 formatDBTime(r.LastActiveAt),
		LastRunAt:                    formatDBTime(r.LastRunAt),
		LastFinishAt:                 formatDBTime(r.LastFinishAt),
		Team:                         deref(r.TeamSlug),
	}
	if resp.Phase == "" {
		resp.Phase = "Pending"
	}
	if deref(r.DesiredState) == "" {
		resp.State = "Running"
	} else {
		resp.State = deref(r.DesiredState)
	}
	resp.RunningTaskCount = r.RunningTaskCount
	unmarshalJSON(r.SkillsJSON, &resp.Skills)
	unmarshalJSON(r.MCPServersJSON, &resp.McpServers)
	unmarshalJSON(r.ChannelPolicyJSON, &resp.ChannelPolicy)
	unmarshalJSON(r.EnvJSON, &resp.Env)
	return resp
}

// --- small helpers ---

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// strPtrOrNil is the SQL-arg form of an optional string column: "" → NULL.
// A *string driver argument is also valid in struct fields.
func strPtrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Both marshal helpers return *string: NULL for empty/nil values, the JSON
// text otherwise. Works as SQL arg (nil → NULL) and as WorkerRow *string
// struct field (same convention as strPtrOrNil).
func marshalOr(v any) *string {
	switch t := v.(type) {
	case map[string]string:
		if len(t) == 0 {
			return nil
		}
	case []string:
		if len(t) == 0 {
			return nil
		}
	}
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	s := string(b)
	return &s
}

func marshalPtrOr(v any) *string {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	s := string(b)
	return &s
}

func unmarshalJSON(s *string, out any) {
	if s == nil || *s == "" {
		return
	}
	_ = json.Unmarshal([]byte(*s), out)
}

func formatDBTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// parseStatusTime parses an inbound status timestamp (RFC3339 as pushed
// by the controller, with a MySQL-layout fallback); empty/invalid → NULL.
func parseStatusTime(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	layouts := []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05.999999", "2006-01-02 15:04:05"}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.UTC()
		}
	}
	return nil
}
