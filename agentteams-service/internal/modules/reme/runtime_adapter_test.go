package reme

import (
	"testing"
)

func TestResolveRuntimeAdapterPointerOnly(t *testing.T) {
	qp, err := ResolveRuntimeAdapter("agent-1", RuntimeQwenPaw)
	if err != nil {
		t.Fatal(err)
	}
	hm, err := ResolveRuntimeAdapter("agent-1", RuntimeHermes)
	if err != nil {
		t.Fatal(err)
	}
	oc, err := ResolveRuntimeAdapter("agent-1", RuntimeOpenClaw)
	if err != nil {
		t.Fatal(err)
	}
	dsh, err := ResolveRuntimeAdapter("agent-1", RuntimeDeepSeekHarness)
	if err != nil {
		t.Fatal(err)
	}
	if qp.WorkspaceDir != "/data/reme/agent-1" || hm.WorkspaceDir != qp.WorkspaceDir ||
		oc.WorkspaceDir != qp.WorkspaceDir || dsh.WorkspaceDir != qp.WorkspaceDir {
		t.Fatalf("workspace_dir must be runtime-neutral: %+v %+v %+v %+v", qp, hm, oc, dsh)
	}
	if qp.Transport != TransportEmbedded || hm.Transport != TransportHTTP ||
		oc.Transport != TransportHTTP || dsh.Transport != TransportHTTP {
		t.Fatalf("unexpected transports: %+v %+v %+v %+v", qp, hm, oc, dsh)
	}
	for _, spec := range []*RuntimeAdapterSpec{qp, hm, oc, dsh} {
		if spec.DailyDir != "memory" || spec.DigestDir != "digest" {
			t.Fatalf("unexpected dir mapping: %+v", spec)
		}
	}
}

func TestResolveRuntimeAdapterRejectsBadInput(t *testing.T) {
	if _, err := ResolveRuntimeAdapter("", RuntimeQwenPaw); err == nil {
		t.Fatal("empty agent id must error")
	}
	if _, err := ResolveRuntimeAdapter("a/b", RuntimeQwenPaw); err == nil {
		t.Fatal("agent id with slash must error")
	}
	if _, err := ResolveRuntimeAdapter("agent-1", "claude-code"); err == nil {
		t.Fatal("unknown runtime must error")
	}
}

func TestPlanRuntimeSwitchPointerOnly(t *testing.T) {
	plan, err := PlanRuntimeSwitch(RuntimeQwenPaw, RuntimeHermes, "/data/reme/agent-1", RuntimeQwenPaw)
	if err != nil {
		t.Fatal(err)
	}
	if plan.WorkspaceDir != "/data/reme/agent-1" {
		t.Fatalf("plan must keep the same workspace_dir: %+v", plan)
	}
	if len(plan.Steps) != 3 {
		t.Fatalf("unexpected steps: %+v", plan.Steps)
	}
}

func TestPlanRuntimeSwitchSingleWriter(t *testing.T) {
	if _, err := PlanRuntimeSwitch(RuntimeQwenPaw, RuntimeHermes, "/data/reme/agent-1", RuntimeOpenClaw); err == nil {
		t.Fatal("switch while another runtime writes must error")
	}
	if _, err := PlanRuntimeSwitch(RuntimeQwenPaw, RuntimeQwenPaw, "/data/reme/agent-1", ""); err == nil {
		t.Fatal("same-runtime switch must error")
	}
	if _, err := PlanRuntimeSwitch(RuntimeQwenPaw, RuntimeHermes, "", ""); err == nil {
		t.Fatal("empty workspace_dir must error")
	}
	if _, err := PlanRuntimeSwitch("nope", RuntimeHermes, "/data/reme/agent-1", ""); err == nil {
		t.Fatal("unknown source runtime must error")
	}
}
