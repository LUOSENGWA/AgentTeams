package service

import (
	"context"
	"testing"

	v1beta1 "github.com/agentscope-ai/AgentTeams/agentteams-controller/api/v1beta1"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss/ossfake"
	"sigs.k8s.io/yaml"
)

func readRuntimeDoc(t *testing.T, store *ossfake.Memory, name string) memberRuntimeConfigDocument {
	t.Helper()
	body, err := store.GetObject(context.Background(), "agents/"+name+"/runtime/runtime.yaml")
	if err != nil {
		t.Fatalf("read runtime.yaml: %v", err)
	}
	var doc memberRuntimeConfigDocument
	if err := yaml.Unmarshal(body, &doc); err != nil {
		t.Fatalf("unmarshal runtime.yaml: %v", err)
	}
	return doc
}

func TestDSHRuntimeNativeFieldsSurviveReconcile(t *testing.T) {
	store := ossfake.NewMemory()
	deployer := NewDeployer(DeployerConfig{OSS: store})
	req := MemberRuntimeConfigDeployRequest{
		Name: "dsh-legacy", RuntimeName: "dsh-legacy", Runtime: "deepseek-harness", Role: "worker",
		Spec: v1beta1.WorkerSpec{
			Model: "team-model",
			Env: map[string]string{
				"AGENTTEAMS_MODEL_MAX_TOKENS":          "8192",
				"DSH_MODEL_API":                        "openai-responses",
				"AGENTTEAMS_DSH_TASK_TIMEOUT_SECONDS":  "900",
			},
		},
	}
	if err := deployer.DeployMemberRuntimeConfig(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	doc := readRuntimeDoc(t, store, "dsh-legacy")
	if doc.Desired.Model == nil || doc.Desired.Model.MaxTokens != 8192 || doc.Desired.Model.Wire != "openai-responses" {
		t.Fatalf("model limits not persisted: %+v", doc.Desired.Model)
	}
	if doc.Desired.Runtime == nil || doc.Desired.Runtime.TurnTimeoutSeconds != 900 {
		t.Fatalf("turn timeout not persisted: %+v", doc.Desired.Runtime)
	}

	// A reconcile rebuilds the document from the Worker spec only; the values
	// must survive through the previous-document merge.
	req.Spec.Env = nil
	req.Generation = 2
	if err := deployer.DeployMemberRuntimeConfig(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	doc = readRuntimeDoc(t, store, "dsh-legacy")
	if doc.Desired.Model == nil || doc.Desired.Model.MaxTokens != 8192 || doc.Desired.Model.Wire != "openai-responses" {
		t.Fatalf("reconcile dropped model limits: %+v", doc.Desired.Model)
	}
	if doc.Desired.Runtime == nil || doc.Desired.Runtime.TurnTimeoutSeconds != 900 {
		t.Fatalf("reconcile dropped turn timeout: %+v", doc.Desired.Runtime)
	}
}

func TestPiRuntimeLimitsSurviveReconcile(t *testing.T) {
	store := ossfake.NewMemory()
	deployer := NewDeployer(DeployerConfig{OSS: store})
	req := MemberRuntimeConfigDeployRequest{
		Name: "pi-legacy", RuntimeName: "pi-legacy", Runtime: "pi", Role: "worker",
		Spec: v1beta1.WorkerSpec{
			Model: "team-model",
			Env: map[string]string{
				"AGENTTEAMS_PI_MAX_ROOM_PROCESSES":       "8",
				"AGENTTEAMS_PI_IDLE_REAP_MINUTES":        "15",
				"AGENTTEAMS_PI_TURN_TIMEOUT_SECONDS":     "600",
				"AGENTTEAMS_PI_MIRROR_INTERVAL_SECONDS":  "30",
			},
		},
	}
	if err := deployer.DeployMemberRuntimeConfig(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	doc := readRuntimeDoc(t, store, "pi-legacy")
	if doc.Desired.PI == nil || doc.Desired.PI.MaxRoomProcesses != 8 || doc.Desired.PI.IdleReapMinutes != 15 ||
		doc.Desired.PI.TurnTimeoutSeconds != 600 || doc.Desired.PI.MirrorIntervalSeconds != 30 {
		t.Fatalf("pi limits not persisted: %+v", doc.Desired.PI)
	}

	req.Spec.Env = nil
	req.Generation = 2
	if err := deployer.DeployMemberRuntimeConfig(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	doc = readRuntimeDoc(t, store, "pi-legacy")
	if doc.Desired.PI == nil || doc.Desired.PI.MaxRoomProcesses != 8 || doc.Desired.PI.TurnTimeoutSeconds != 600 {
		t.Fatalf("reconcile dropped pi limits: %+v", doc.Desired.PI)
	}
}

func TestDSHWireLegacyValueProjectsAsCompletions(t *testing.T) {
	store := ossfake.NewMemory()
	deployer := NewDeployer(DeployerConfig{OSS: store})
	req := MemberRuntimeConfigDeployRequest{
		Name: "dsh-old", RuntimeName: "dsh-old", Runtime: "deepseek-harness", Role: "worker",
		Spec: v1beta1.WorkerSpec{Model: "team-model", Env: map[string]string{"DSH_MODEL_API": "agentteams-gateway"}},
	}
	if err := deployer.DeployMemberRuntimeConfig(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	doc := readRuntimeDoc(t, store, "dsh-old")
	if doc.Desired.Model == nil || doc.Desired.Model.Wire != "openai-completions" {
		t.Fatalf("legacy wire value not normalized: %+v", doc.Desired.Model)
	}
}
