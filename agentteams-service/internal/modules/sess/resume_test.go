package sess

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

func resumeTestSession() *Session {
	gen := int64(1)
	return &Session{SessionID: "ses_resume", ContentMode: ContentModePlaintext, RedactionState: "none",
		CurrentRuntime: "dsh", CurrentInstanceID: "inst-1", CurrentProcessID: "proc-7", CurrentGeneration: &gen}
}

func resumeTestEvents() []Event {
	return []Event{
		{SchemaVersion: 1, SessionID: "ses_resume", Seq: 1, EventID: "e1", Kind: KindUser, Role: "user",
			Actor: Actor{Type: "human", ID: "h1"}, Origin: Origin{Runtime: "dsh"},
			Content: json.RawMessage(`[{"type":"text","text":"hello"}]`), ContentBytes: 8,
			RecordedAt: "2026-12-14T22:00:00.000001Z",
			Visibility: Visibility{Scope: "session", Class: "session", ACLTags: []string{}}, Redaction: Redaction{State: "none"}},
		{SchemaVersion: 1, SessionID: "ses_resume", Seq: 2, EventID: "e2", Kind: KindAssistant, Role: "assistant",
			Actor: Actor{Type: "agent", ID: "w1"}, Origin: Origin{Runtime: "dsh"},
			Content: json.RawMessage(`[{"type":"text","text":"ok"}]`), ContentBytes: 8,
			RecordedAt: "2026-12-14T22:00:01.000001Z",
			Visibility: Visibility{Scope: "session", Class: "session", ACLTags: []string{}}, Redaction: Redaction{State: "none"}},
	}
}

func TestBuildResumeManifestDeterministicAndVerifiable(t *testing.T) {
	gen := time.Date(2026, 12, 14, 23, 0, 0, 0, time.UTC)
	target := ResumeEndpoint{Runtime: "pi"}
	first, err := BuildResumeManifest(resumeTestSession(), resumeTestEvents(), nil, 1, 2, target, gen)
	if err != nil {
		t.Fatal(err)
	}
	// Shuffled input order must produce byte-identical output.
	ev := resumeTestEvents()
	second, err := BuildResumeManifest(resumeTestSession(), []Event{ev[1], ev[0]}, nil, 1, 2, target, gen)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.ManifestJSON, second.ManifestJSON) || !bytes.Equal(first.TailJSONL, second.TailJSONL) {
		t.Fatal("resume manifest is not deterministic under input reorder")
	}
	m := first.Manifest
	if m.Kind != ResumeManifestKind || m.BoundarySeq != 2 || m.FromSeq != 1 || m.ToSeq != 2 || m.EventCount != 2 {
		t.Errorf("manifest = %+v", m)
	}
	if m.Source.Runtime != "dsh" || m.Source.InstanceID != "inst-1" || m.Source.Generation == nil || *m.Source.Generation != 1 {
		t.Errorf("source = %+v", m.Source)
	}
	if m.Target.Runtime != "pi" || m.ResumePolicy != DefaultResumePolicy || m.Canonicalization != CanonicalizationJCS {
		t.Errorf("target/policy = %+v policy=%q", m.Target, m.ResumePolicy)
	}
	if m.TailSHA256 != sha256Hex(first.TailJSONL) {
		t.Error("tail_sha256 does not match tail bytes")
	}
	// Round-trip: parse + verify against the delivered tail.
	parsed, err := ParseResumeManifest(first.ManifestJSON)
	if err != nil {
		t.Fatalf("ParseResumeManifest: %v", err)
	}
	if !reflect.DeepEqual(parsed, m) {
		t.Errorf("parsed manifest differs: %+v vs %+v", parsed, m)
	}
	if err := VerifyResumeManifest(parsed, first.TailJSONL); err != nil {
		t.Fatalf("VerifyResumeManifest: %v", err)
	}
	if err := VerifyResumeManifest(parsed, bytes.TrimSuffix(first.TailJSONL, []byte("\n"))); !errors.Is(err, ErrResumeMismatch) {
		t.Errorf("tampered tail err = %v, want ErrResumeMismatch", err)
	}
}

func TestBuildResumeManifestRejectsInvalidHandoffs(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Session, *ResumeEndpoint, *int64, *int64)
	}{
		{"same runtime", func(_ *Session, tgt *ResumeEndpoint, _, _ *int64) { tgt.Runtime = "dsh" }},
		{"empty target", func(_ *Session, tgt *ResumeEndpoint, _, _ *int64) { tgt.Runtime = "" }},
		{"no source runtime", func(s *Session, _ *ResumeEndpoint, _, _ *int64) { s.CurrentRuntime = "" }},
		{"boundary beyond last event", func(_ *Session, _ *ResumeEndpoint, _, to *int64) { *to = 3 }},
		{"range starts after first event", func(_ *Session, _ *ResumeEndpoint, from, _ *int64) { *from = 2 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := resumeTestSession()
			target := ResumeEndpoint{Runtime: "pi"}
			from, to := int64(1), int64(2)
			tc.mutate(sess, &target, &from, &to)
			if _, err := BuildResumeManifest(sess, resumeTestEvents(), nil, from, to, target, testNow); err == nil {
				t.Fatal("invalid handoff accepted")
			}
		})
	}
	if _, err := BuildResumeManifest(nil, nil, nil, 0, 0, ResumeEndpoint{Runtime: "pi"}, testNow); !errors.Is(err, ErrInvalidSession) {
		t.Errorf("nil session err = %v", err)
	}
	bad := resumeTestEvents()
	bad[0].SessionID = "ses_other"
	if _, err := BuildResumeManifest(resumeTestSession(), bad, nil, 1, 2, ResumeEndpoint{Runtime: "pi"}, testNow); err == nil {
		t.Error("mismatched event session accepted")
	}
}

func TestParseResumeManifestRequiresCanonicalForm(t *testing.T) {
	out, err := BuildResumeManifest(resumeTestSession(), resumeTestEvents(), nil, 1, 2, ResumeEndpoint{Runtime: "pi"}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	// Re-marshal via a generic map (unsorted by Go map iteration is not
	// guaranteed, but json.Marshal sorts map keys; use a hand-edited form
	// with a trailing space instead to break canonical byte equality).
	sloppy := append(append([]byte(nil), out.ManifestJSON...), ' ')
	if _, err := ParseResumeManifest(sloppy); !errors.Is(err, ErrInvalidResume) {
		t.Errorf("non-canonical manifest err = %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(out.ManifestJSON, &decoded); err != nil {
		t.Fatal(err)
	}
	decoded["kind"] = "same_runtime_resume"
	renamed, err := json.Marshal(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseResumeManifest(renamed); !errors.Is(err, ErrInvalidResume) {
		t.Errorf("wrong kind err = %v", err)
	}
}
