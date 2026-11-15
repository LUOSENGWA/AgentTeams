package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrRateLimited marks a create rejected by a quota policy
// (config.policy kind=quota). The HTTP layer maps it to 429 rate_limited.
var ErrRateLimited = errors.New("task: rate_limited (quota exceeded)")

// QuotaPolicySource resolves the configured task quota for a project scope.
// A nil source (or ok=false) means no quota enforcement.
type QuotaPolicySource interface {
	QuotaFor(ctx context.Context, projectUID string) (maxTasks int, ok bool, err error)
}

// checkQuotaTx enforces the configured task quota inside the create
// transaction so concurrent creates cannot overshoot the limit.
func (s *Store) checkQuotaTx(ctx context.Context, tx *sql.Tx, projectUID string) error {
	if s.Policies == nil {
		return nil
	}
	maxTasks, ok, err := s.Policies.QuotaFor(ctx, projectUID)
	if err != nil {
		return fmt.Errorf("task: quota policy: %w", err)
	}
	if !ok {
		return nil
	}
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks WHERE project_uid = ?", projectUID).Scan(&count); err != nil {
		return fmt.Errorf("task: quota count: %w", err)
	}
	if count >= maxTasks {
		return fmt.Errorf("%w: project %s already has %d task(s), max %d", ErrRateLimited, projectUID, count, maxTasks)
	}
	return nil
}
