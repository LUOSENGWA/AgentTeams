package athpext

import (
	"strings"
	"testing"
)

// draft mirrors the DSH/Hermes/Codex external drafts (T-57): KB declared,
// TRACE not_verified, no managed image.
const draftProfile = `{
  "harness": {"name": "deepseek-harness-external", "deploymentModes": ["external-managed"]},
  "capabilities": {
    "knowledge": {"state": "declared", "notes": "KB W3 declared only"},
    "trace": {"state": "not_verified", "notes": "Audit events only; no OTel export"}
  }
}`

func TestValidateDraftPassesAndReportsPending(t *testing.T) {
	if err := ValidateExternalManagedProfile([]byte(draftProfile)); err != nil {
		t.Fatalf("draft profile should pass: %v", err)
	}
	pending, err := PendingReadbacks([]byte(draftProfile))
	if err != nil {
		t.Fatalf("PendingReadbacks: %v", err)
	}
	if got := strings.Join(pending, ","); got != "KB W3,TRACE" {
		t.Fatalf("pending = %v, want [KB W3 TRACE]", pending)
	}
}

func TestValidateRejectsMissingExternalManaged(t *testing.T) {
	doc := `{"harness": {"deploymentModes": []}, "capabilities": {"knowledge": {"state": "declared"}, "trace": {"state": "not_verified"}}}`
	if err := ValidateExternalManagedProfile([]byte(doc)); err == nil || !strings.Contains(err.Error(), "external-managed") {
		t.Fatalf("err = %v, want external-managed requirement", err)
	}
}

func TestValidateRejectsManagedImage(t *testing.T) {
	doc := `{"harness": {"deploymentModes": ["external-managed", "managed-image"]}, "capabilities": {"knowledge": {"state": "declared"}, "trace": {"state": "not_verified"}}}`
	if err := ValidateExternalManagedProfile([]byte(doc)); err == nil || !strings.Contains(err.Error(), "managed-image") {
		t.Fatalf("err = %v, want managed-image rejection", err)
	}
}

func TestValidateRejectsUnprovenKBVerified(t *testing.T) {
	doc := `{"harness": {"deploymentModes": ["external-managed"]}, "capabilities": {
		"knowledge": {"state": "verified", "evidence": [{"kind": "run", "ref": "state/r1-2/evidence/w4-kb-ui-verify/README.md", "note": "KB UI scopes 200"}]},
		"trace": {"state": "not_verified"}}}`
	if err := ValidateExternalManagedProfile([]byte(doc)); err == nil || !strings.Contains(err.Error(), "KB W3") {
		t.Fatalf("err = %v, want KB W3 evidence requirement", err)
	}
}

func TestValidateAcceptsKBVerifiedWithW3Evidence(t *testing.T) {
	doc := `{"harness": {"deploymentModes": ["external-managed"]}, "capabilities": {
		"knowledge": {"state": "verified", "evidence": [{"kind": "run", "ref": "state/r1-2/evidence/t57-kb-w3/README.md", "note": "harness memory_search/memory_remember W3 readback"}]},
		"trace": {"state": "not_verified"}}}`
	if err := ValidateExternalManagedProfile([]byte(doc)); err != nil {
		t.Fatalf("KB verified with W3 run evidence should pass: %v", err)
	}
	pending, err := PendingReadbacks([]byte(doc))
	if err != nil {
		t.Fatalf("PendingReadbacks: %v", err)
	}
	if len(pending) != 1 || pending[0] != "TRACE" {
		t.Fatalf("pending = %v, want [TRACE]", pending)
	}
}

func TestValidateRejectsUnprovenTRACEVerified(t *testing.T) {
	doc := `{"harness": {"deploymentModes": ["external-managed"]}, "capabilities": {
		"knowledge": {"state": "declared"},
		"trace": {"state": "verified", "notes": "audit events only"}}}`
	if err := ValidateExternalManagedProfile([]byte(doc)); err == nil || !strings.Contains(err.Error(), "TRACE") {
		t.Fatalf("err = %v, want TRACE readback evidence requirement", err)
	}
}

func TestValidateAcceptsTRACEVerifiedWithReadbackEvidence(t *testing.T) {
	doc := `{"harness": {"deploymentModes": ["external-managed"]}, "capabilities": {
		"knowledge": {"state": "declared"},
		"trace": {"state": "verified", "evidence": [{"kind": "run", "ref": "state/r1-2/evidence/t57-trace/README.md", "note": "external TRACE readback by trace id"}]}}}`
	if err := ValidateExternalManagedProfile([]byte(doc)); err != nil {
		t.Fatalf("TRACE verified with readback evidence should pass: %v", err)
	}
}

func TestValidateRequiresKnowledgeAndTrace(t *testing.T) {
	doc := `{"harness": {"deploymentModes": ["external-managed"]}, "capabilities": {}}`
	if err := ValidateExternalManagedProfile([]byte(doc)); err == nil {
		t.Fatal("missing knowledge/trace should be rejected")
	}
}

func TestValidateRejectsInvalidJSON(t *testing.T) {
	if err := ValidateExternalManagedProfile([]byte("{")); err == nil {
		t.Fatal("invalid JSON should be rejected")
	}
}
