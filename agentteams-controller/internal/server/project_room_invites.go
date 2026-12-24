package server

// Project room invite sync: the missing link between a project's data ACL
// and Matrix room membership. Every cycle the leader replica reads the
// service's direct-human invitation targets for active primary project
// rooms and asks the Matrix client to invite each human. It is one-way and
// idempotent: the Matrix client treats an already-joined or already-invited
// user as success, and a failed invitation is retried on the next cycle.
// Revocation and team-derived invitations are intentionally out of scope.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	v1beta1 "github.com/agentscope-ai/AgentTeams/agentteams-controller/api/v1beta1"
	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/matrix"
)

const projectRoomInvitesPath = "/internal/v1/projects/room-invites"

const projectRoomAccessPath = "/internal/v1/projects/room-access"

const projectRoomInvitesBodyLimit = 4 << 20

// ProjectRoomInviteSyncer periodically invites direct human project ACL
// members, and external agents whose role-derived scope matches the project
// ACL, to the project's active primary Matrix room.
type ProjectRoomInviteSyncer struct {
	Matrix   matrix.Client
	BaseURL  string
	Token    string
	Interval time.Duration
	HTTP     *http.Client
	Now      func() time.Time
	// Reader/Namespace enable external-agent invitations. Nil Reader keeps
	// the direct-human-only behavior.
	Reader    client.Reader
	Namespace string
	// ExternalAgents is the R3 EA lookup shared with the server. Nil keeps
	// the CR-backed list/scope over Reader.
	ExternalAgents authpkg.ExternalAgentLookup

	mu      sync.Mutex
	blocked map[string]time.Time
}

// inviterJoinCooldown is how long a room is skipped after an invite failed
// because the controller's Matrix user is not in the room. Only a room
// member can add it, so per-cycle retries cannot succeed.
const inviterJoinCooldown = 10 * time.Minute

// NewProjectRoomInviteSyncer builds the sync runnable with the controller's
// existing Matrix client and service endpoint/token pair.
func NewProjectRoomInviteSyncer(matrixClient matrix.Client, baseURL, token string) *ProjectRoomInviteSyncer {
	return &ProjectRoomInviteSyncer{
		Matrix:   matrixClient,
		BaseURL:  baseURL,
		Token:    token,
		Interval: 30 * time.Second,
		HTTP:     &http.Client{Timeout: 10 * time.Second},
		Now:      time.Now,
	}
}

// NewProjectRoomInviteSyncerWithAgents additionally reconciles external
// agents (assistants and workers) into project rooms from their role-derived
// team scope and the project ACL rows.
func NewProjectRoomInviteSyncerWithAgents(reader client.Reader, namespace string, matrixClient matrix.Client, baseURL, token string) *ProjectRoomInviteSyncer {
	s := NewProjectRoomInviteSyncer(matrixClient, baseURL, token)
	s.Reader = reader
	s.Namespace = namespace
	return s
}

// NeedLeaderElection makes only the leader replica run the sync. Invites are
// idempotent, but duplicate polling and Matrix traffic are unnecessary.
func (s *ProjectRoomInviteSyncer) NeedLeaderElection() bool { return true }

// Start implements manager.Runnable and stops when ctx is cancelled.
func (s *ProjectRoomInviteSyncer) Start(ctx context.Context) error {
	if s.Matrix == nil || strings.TrimSpace(s.BaseURL) == "" || strings.TrimSpace(s.Token) == "" {
		return nil
	}
	interval := s.Interval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	logger := log.FromContext(ctx).WithName("project-room-invites")
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := s.SyncOnce(ctx); err != nil && ctx.Err() == nil {
			logger.Error(err, "project room invite sync failed")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

type projectRoomInviteTarget struct {
	RoomID       string `json:"room_id"`
	MatrixUserID string `json:"matrix_user_id"`
}

type projectRoomInviteTargets struct {
	Invites []projectRoomInviteTarget `json:"invites"`
}

type projectRoomAccessTarget struct {
	RoomID     string   `json:"room_id"`
	ProjectUID string   `json:"project_uid"`
	Members    []string `json:"members"`
	Teams      []string `json:"teams"`
}

type projectRoomAccessTargets struct {
	Rooms []projectRoomAccessTarget `json:"rooms"`
}

// SyncOnce fetches one invitation target batch and invites each human to its
// room. A service request/decode failure is returned for retry; individual
// Matrix failures are logged and retried on the next cycle.
func (s *ProjectRoomInviteSyncer) SyncOnce(ctx context.Context) error {
	if s.Matrix == nil || strings.TrimSpace(s.BaseURL) == "" || strings.TrimSpace(s.Token) == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		trimTrailingSlash(s.BaseURL)+projectRoomInvitesPath, nil)
	if err != nil {
		return fmt.Errorf("build project room invite request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.Token)
	req.Header.Set(internalTimestampHeader, s.now().UTC().Format(time.RFC3339))
	req.Header.Set(internalRequestIDHeader, newPushID())

	resp, err := s.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("get project room invite targets: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("project room invite targets rejected: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, projectRoomInvitesBodyLimit))
	if err != nil {
		return fmt.Errorf("read project room invite targets: %w", err)
	}
	var targets projectRoomInviteTargets
	if err := json.Unmarshal(body, &targets); err != nil {
		return fmt.Errorf("decode project room invite targets: %w", err)
	}

	seen := make(map[string]bool, len(targets.Invites))
	logger := log.FromContext(ctx).WithName("project-room-invites")
	for _, target := range targets.Invites {
		roomID := strings.TrimSpace(target.RoomID)
		matrixUserID := strings.TrimSpace(target.MatrixUserID)
		if roomID == "" || matrixUserID == "" {
			continue
		}
		key := roomID + "\x00" + matrixUserID
		if seen[key] {
			continue
		}
		seen[key] = true
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.roomBlocked(roomID) {
			continue
		}
		if err := s.Matrix.InviteToRoom(ctx, roomID, matrixUserID); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.inviteFailed(logger.WithValues("matrix_user_id", matrixUserID), roomID, "project room invite failed", err)
		}
	}
	return s.inviteExternalAgents(ctx, seen)
}

// inviteExternalAgents invites bound external agents into project rooms whose
// ACL grants match their role-derived scope:
//   - assistant (secretary): the owner's direct project_members row, the
//     agent's own direct row, or a project_teams grant of a team in the
//     owner-derived effective scope;
//   - worker: the agent's own direct row or a project_teams grant of its
//     authoritative team (ownerHuman never grants a worker project access).
//
// Invitations are idempotent and retried on the next cycle; revocation
// cleanup is left to Matrix room administration.
func (s *ProjectRoomInviteSyncer) inviteExternalAgents(ctx context.Context, seen map[string]bool) error {
	lookup := s.ExternalAgents
	if lookup == nil {
		if s.Reader == nil || strings.TrimSpace(s.Namespace) == "" {
			return nil
		}
		lookup = authpkg.NewCRExternalAgentLookup(s.Reader, s.Namespace)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		trimTrailingSlash(s.BaseURL)+projectRoomAccessPath, nil)
	if err != nil {
		return fmt.Errorf("build project room access request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.Token)
	req.Header.Set(internalTimestampHeader, s.now().UTC().Format(time.RFC3339))
	req.Header.Set(internalRequestIDHeader, newPushID())
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("get project room access: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("project room access rejected: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, projectRoomInvitesBodyLimit))
	if err != nil {
		return fmt.Errorf("read project room access: %w", err)
	}
	var access projectRoomAccessTargets
	if err := json.Unmarshal(body, &access); err != nil {
		return fmt.Errorf("decode project room access: %w", err)
	}
	agents, err := lookup.ListExternalAgents(ctx)
	if err != nil {
		return fmt.Errorf("list external agents for project room invites: %w", err)
	}
	logger := log.FromContext(ctx).WithName("project-room-invites")
	now := s.now()
	for _, room := range access.Rooms {
		roomID := strings.TrimSpace(room.RoomID)
		if roomID == "" {
			continue
		}
		members := make(map[string]bool, len(room.Members))
		for _, member := range room.Members {
			if member = strings.TrimSpace(member); member != "" {
				members[member] = true
			}
		}
		teams := make(map[string]bool, len(room.Teams))
		for _, team := range room.Teams {
			if team = strings.TrimSpace(team); team != "" {
				teams[team] = true
			}
		}
		for i := range agents {
			agent := &agents[i]
			if !externalAgentBound(agent, now) {
				continue
			}
			matrixUserID := strings.TrimSpace(agent.Status.MatrixUserID)
			if !strings.HasPrefix(matrixUserID, "@") {
				continue
			}
			effective, err := lookup.ExternalAgentTeamScope(ctx, agent)
			if err != nil {
				continue // fail closed: invalid role/team/roster binding
			}
			teamMatch := false
			for _, team := range effective {
				if teams[team] {
					teamMatch = true
					break
				}
			}
			selfMatch := members[agent.Name] || members[agent.Spec.MatrixHandle] || members[matrixLocalpart(matrixUserID)]
			allowed := selfMatch || teamMatch
			if agent.Spec.EffectiveRole() == v1beta1.ExternalAgentRoleAssistant {
				owner := strings.TrimSpace(agent.Spec.OwnerHuman)
				allowed = allowed || (owner != "" && members[owner])
			}
			if !allowed {
				continue
			}
			key := roomID + "\x00" + matrixUserID
			if seen[key] {
				continue
			}
			seen[key] = true
			if err := ctx.Err(); err != nil {
				return err
			}
			if s.roomBlocked(roomID) {
				continue
			}
			if err := s.Matrix.InviteToRoom(ctx, roomID, matrixUserID); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				s.inviteFailed(logger.WithValues("matrix_user_id", matrixUserID, "agent", agent.Name), roomID,
					"project room external agent invite failed", err)
			}
		}
	}
	return nil
}

// roomBlocked reports whether invites into roomID are paused because the
// controller's Matrix user is not a room member yet.
func (s *ProjectRoomInviteSyncer) roomBlocked(roomID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	until, ok := s.blocked[roomID]
	return ok && s.now().Before(until)
}

// blockRoom pauses invites into roomID for inviterJoinCooldown and reports
// whether this call started the pause, so the cause is logged once.
func (s *ProjectRoomInviteSyncer) blockRoom(roomID string) (time.Time, bool) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.blocked == nil {
		s.blocked = map[string]time.Time{}
	}
	if existing, ok := s.blocked[roomID]; ok && now.Before(existing) {
		return existing, false
	}
	until := now.Add(inviterJoinCooldown)
	s.blocked[roomID] = until
	return until, true
}

// inviterNotJoined reports whether an invite failed because the controller's
// Matrix user is not in the room. Matrix requires the inviter to be joined.
func inviterNotJoined(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "must be joined in the room") ||
		strings.Contains(message, "are not in the room")
}

// inviteFailed records one failed invite: an inviter that is not joined
// pauses the room and is reported once, other failures keep the per-cycle
// retry with the original error log.
func (s *ProjectRoomInviteSyncer) inviteFailed(logger logr.Logger, roomID, message string, err error) {
	if inviterNotJoined(err) {
		if until, first := s.blockRoom(roomID); first {
			logger.Info("project room invites paused: controller is not a room member",
				"room_id", roomID, "retry_after", until.UTC().Format(time.RFC3339))
		}
		return
	}
	logger.Error(err, message, "room_id", roomID)
}

// matrixLocalpart returns the localpart of @localpart:server.
func matrixLocalpart(matrixUserID string) string {
	text := strings.TrimPrefix(strings.TrimSpace(matrixUserID), "@")
	if idx := strings.Index(text, ":"); idx >= 0 {
		text = text[:idx]
	}
	return text
}

func (s *ProjectRoomInviteSyncer) httpClient() *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (s *ProjectRoomInviteSyncer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}
