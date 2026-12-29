package resources

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

// G3b 导入回滚（代码级）：每个导入项在独立事务内执行；事务内任一写失败
// 必须 Rollback（先执行的 UPDATE 不得提交），且坏项不得毒化后续项。
// 批次不是 all-or-nothing：已提交项保持提交，错误按项报告（见
// ImportWorkers/ImportHumans 的 per-item 语义）；M0/M5 级恢复点回滚
// 仍属发布窗口/T-69 迁移链，见 evidence t68-gates2-20261229。

func TestImportWorkerRollsBackOnUIDConflictAfterUpdate(t *testing.T) {
	store, mock := newMockStore(t)
	storedUID := "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	annotatedUID := "01ARZ3NDEKTSV4RRFFQ69G5FBW"

	doc := json.RawMessage(`{"metadata":{"name":"worker-a","annotations":{"agentteams.io/worker-id":"` + annotatedUID + `"}},"spec":{"model":"m1"}}`)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT generation, version, deleted_at, worker_uid FROM workers WHERE name = ? FOR UPDATE")).
		WithArgs("worker-a").
		WillReturnRows(sqlmock.NewRows([]string{"generation", "version", "deleted_at", "worker_uid"}).
			AddRow(int64(1), int64(2), nil, storedUID))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE workers SET")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// worker_uid 冲突在 UPDATE 之后才判定：必须 Rollback 而非 Commit。
	mock.ExpectRollback()

	result, err := store.ImportWorkers(context.Background(), []json.RawMessage{doc}, true)
	if err != nil {
		t.Fatalf("ImportWorkers: %v", err)
	}
	if result.Updated != 0 || result.Created != 0 {
		t.Fatalf("result = %+v, want no created/updated on conflict", result)
	}
	if len(result.Errors) != 1 {
		t.Fatalf("result.Errors = %v, want 1", result.Errors)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations: %v", err)
	}
}

func TestImportHumanRollsBackOnAccessFailureAfterUpdate(t *testing.T) {
	store, mock := newMockStore(t)
	uid := "01ARZ3NDEKTSV4RRFFQ69G5FAV"

	doc := json.RawMessage(`{"metadata":{"name":"alice"},"spec":{"accessibleTeams":["team-a"]}}`)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT human_uid, human_json FROM humans WHERE username = ? FOR UPDATE")).
		WithArgs("alice").
		WillReturnRows(sqlmock.NewRows([]string{"human_uid", "human_json"}).
			AddRow(uid, `{"metadata":{"name":"alice"},"spec":{}}`))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM human_deletions WHERE human_uid = ?")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE humans SET human_json = ?, updated_at = ? WHERE human_uid = ?")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// replaceHumanAccess 首写失败：UPDATE humans 必须随事务一起 Rollback。
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM human_teams WHERE human_uid = ?")).
		WillReturnError(errors.New("access store unavailable"))
	mock.ExpectRollback()

	result, err := store.ImportHumans(context.Background(), []json.RawMessage{doc})
	if err != nil {
		t.Fatalf("ImportHumans: %v", err)
	}
	if result.Updated != 0 || result.Created != 0 {
		t.Fatalf("result = %+v, want no created/updated on access failure", result)
	}
	if len(result.Errors) != 1 {
		t.Fatalf("result.Errors = %v, want 1", result.Errors)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations: %v", err)
	}
}

func TestImportWorkerBatchBadItemDoesNotPoisonNextItem(t *testing.T) {
	store, mock := newMockStore(t)

	bad := json.RawMessage(`{"metadata":{"name":"bad-worker","annotations":{"agentteams.io/worker-id":"not-a-ulid"}},"spec":{"model":"m1"}}`)
	good := json.RawMessage(`{"metadata":{"name":"worker-b"},"spec":{"model":"m1"}}`)

	// bad: annotation 校验在事务外失败，无 Begin；good: 新行插入并 Commit。
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT generation, version, deleted_at, worker_uid FROM workers WHERE name = ? FOR UPDATE")).
		WithArgs("worker-b").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO workers")).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	result, err := store.ImportWorkers(context.Background(), []json.RawMessage{bad, good}, false)
	if err != nil {
		t.Fatalf("ImportWorkers: %v", err)
	}
	if result.Created != 1 {
		t.Fatalf("result = %+v, want Created=1 (good item committed)", result)
	}
	if len(result.Errors) != 1 {
		t.Fatalf("result.Errors = %v, want 1 (bad item only)", result.Errors)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations: %v", err)
	}
}
