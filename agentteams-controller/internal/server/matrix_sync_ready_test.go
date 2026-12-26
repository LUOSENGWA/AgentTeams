package server

import (
	"context"
	"testing"

	v1beta1 "github.com/agentscope-ai/AgentTeams/agentteams-controller/api/v1beta1"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss/ossfake"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/service"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The R2 gate must fail closed: a stored ready flag alone is not trusted;
// the reported process must equal the registered runtime start.
func TestMatrixSyncReadyForWorker(t *testing.T) {
	ctx := context.Background()
	storage := ossfake.NewMemory()
	store := &service.WorkerMatrixStore{Storage: storage}
	if _, _, err := store.Start(ctx, "w1", service.WorkerStart{InstanceID: "inst-1", ProcessID: "proc-1", Runtime: "qwenpaw"}, ""); err != nil {
		t.Fatalf("Start: %v", err)
	}
	worker := &v1beta1.Worker{
		ObjectMeta: metav1.ObjectMeta{Name: "w1"},
		Spec:       v1beta1.WorkerSpec{WorkerName: "w1"},
		Status:     v1beta1.WorkerStatus{MatrixSyncReady: true, MatrixSyncReadyProcessID: "proc-1"},
	}
	if !matrixSyncReadyForWorker(ctx, storage, worker) {
		t.Fatal("matching process id should be ready")
	}
	worker.Status.MatrixSyncReadyProcessID = "proc-old"
	if matrixSyncReadyForWorker(ctx, storage, worker) {
		t.Fatal("stale process id must not pass (previous process report)")
	}
	worker.Status.MatrixSyncReadyProcessID = "proc-1"
	worker.Status.MatrixSyncReady = false
	if matrixSyncReadyForWorker(ctx, storage, worker) {
		t.Fatal("flag false must not pass")
	}
	if matrixSyncReadyForWorker(ctx, storage, nil) {
		t.Fatal("nil worker must not pass")
	}
}

func TestCoordinationDispatchGatedKind(t *testing.T) {
	if !coordinationDispatchGatedKind("handoff") || !coordinationDispatchGatedKind("task_assigned") {
		t.Fatal("handoff and task_assigned must be gated")
	}
	if coordinationDispatchGatedKind("task_completed") || coordinationDispatchGatedKind("") {
		t.Fatal("other kinds must not be gated")
	}
}
