package sess

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// Cross-runtime resume manifest (M2). Export proves what a seq range
// contains; a resume manifest additionally binds that range to a handoff:
// which runtime hands the session to which other runtime, at which boundary
// seq, under which resume policy. The target runtime must be different from
// the source runtime recorded on the session; resuming on the same runtime
// is an ordinary continue, not a cross-runtime handoff.
//
// The manifest does not copy any runtime-native state. It anchors the tail
// it hands over to the deterministic Export hash of the same seq range, so a
// receiving runtime verifies the tail bytes against TailSHA256 instead of
// trusting a second, divergent copy of the transcript. Persisting the
// manifest into session_handoffs and the handoff state machine remain the
// next slice; this type is the wire/record shape that slice will write.
const ResumeManifestKind = "cross_runtime_resume"

// ResumeEndpoint identifies one side of a handoff. Instance/process and
// generation are optional on the target: the receiving runtime assigns its
// own execution identity when it adopts the session.
type ResumeEndpoint struct {
	Runtime    string `json:"runtime"`
	InstanceID string `json:"instance_id,omitempty"`
	ProcessID  string `json:"process_id,omitempty"`
	Generation *int64 `json:"generation,omitempty"`
}

// ResumeManifest is the deterministic cross-runtime resume record. As with
// Manifest, generated_at is the only intentionally variable field and never
// participates in TailSHA256.
type ResumeManifest struct {
	SchemaVersion    int            `json:"schema_version"`
	Kind             string         `json:"kind"`
	SessionID        string         `json:"session_id"`
	BoundarySeq      int64          `json:"boundary_seq"`
	FromSeq          int64          `json:"from_seq"`
	ToSeq            int64          `json:"to_seq"`
	EventCount       int            `json:"event_count"`
	TailSHA256       string         `json:"tail_sha256"`
	Gaps             []ManifestGap  `json:"gaps"`
	Source           ResumeEndpoint `json:"source"`
	Target           ResumeEndpoint `json:"target"`
	ResumePolicy     string         `json:"resume_policy"`
	RedactionPolicy  string         `json:"redaction_policy"`
	Canonicalization string         `json:"canonicalization"`
	GeneratedAt      string         `json:"generated_at"`
}

// ResumeResult is a resume manifest plus the canonical tail bytes it anchors.
type ResumeResult struct {
	Manifest     ResumeManifest
	ManifestJSON []byte
	TailJSONL    []byte
}

// BuildResumeManifest builds a cross-runtime resume manifest for the seq
// range [fromSeq, toSeq] (the boundary is toSeq, the last seq handed over).
// It is pure: the same inputs always produce byte-identical output, and
// TailSHA256 is the Export events_sha256 of the identical range.
func BuildResumeManifest(session *Session, events []Event, gaps []Gap, fromSeq, toSeq int64, target ResumeEndpoint, generatedAt time.Time) (ResumeResult, error) {
	if session == nil {
		return ResumeResult{}, fmt.Errorf("%w: nil session", ErrInvalidSession)
	}
	if session.CurrentRuntime == "" {
		return ResumeResult{}, fmt.Errorf("%w: session has no source runtime", ErrInvalidResume)
	}
	if target.Runtime == "" {
		return ResumeResult{}, fmt.Errorf("%w: target runtime is required", ErrInvalidResume)
	}
	if target.Runtime == session.CurrentRuntime {
		return ResumeResult{}, fmt.Errorf("%w: target runtime %q equals source runtime", ErrInvalidResume, target.Runtime)
	}
	if fromSeq < 0 || toSeq < 0 || toSeq < fromSeq {
		return ResumeResult{}, fmt.Errorf("%w: invalid resume range [%d,%d]", ErrInvalidRange, fromSeq, toSeq)
	}
	ordered := append([]Event(nil), events...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Seq < ordered[j].Seq })
	for i, e := range ordered {
		if e.SessionID != "" && e.SessionID != session.SessionID {
			return ResumeResult{}, fmt.Errorf("%w: event session_id does not match resume", ErrInvalidEvent)
		}
		if e.Seq < fromSeq || e.Seq > toSeq {
			return ResumeResult{}, fmt.Errorf("%w: event seq %d outside resume range [%d,%d]", ErrInvalidRange, e.Seq, fromSeq, toSeq)
		}
		if i > 0 && ordered[i-1].Seq == e.Seq {
			return ResumeResult{}, fmt.Errorf("%w: duplicate seq %d in resume range", ErrInvalidRange, e.Seq)
		}
	}
	if len(ordered) > 0 {
		if fromSeq < 1 {
			return ResumeResult{}, fmt.Errorf("%w: non-empty resume range must start at seq >= 1", ErrInvalidRange)
		}
		if ordered[len(ordered)-1].Seq != toSeq {
			return ResumeResult{}, fmt.Errorf("%w: boundary seq %d is not the last handed-over event seq %d", ErrInvalidRange, toSeq, ordered[len(ordered)-1].Seq)
		}
	} else if fromSeq != 0 || toSeq != 0 {
		return ResumeResult{}, fmt.Errorf("%w: empty resume range must be 0,0", ErrInvalidRange)
	}
	// Tail hash is exactly the deterministic Export hash of this range.
	export, err := BuildExport(session, ordered, gaps, fromSeq, toSeq, generatedAt)
	if err != nil {
		return ResumeResult{}, err
	}
	manifest := ResumeManifest{
		SchemaVersion:    SchemaVersion,
		Kind:             ResumeManifestKind,
		SessionID:        session.SessionID,
		BoundarySeq:      toSeq,
		FromSeq:          fromSeq,
		ToSeq:            toSeq,
		EventCount:       len(ordered),
		TailSHA256:       export.Manifest.EventsSHA256,
		Gaps:             export.Manifest.Gaps,
		Source:           ResumeEndpoint{Runtime: session.CurrentRuntime, InstanceID: session.CurrentInstanceID, ProcessID: session.CurrentProcessID, Generation: session.CurrentGeneration},
		Target:           target,
		ResumePolicy:     DefaultResumePolicy,
		RedactionPolicy:  export.Manifest.RedactionPolicy,
		Canonicalization: CanonicalizationJCS,
		GeneratedAt:      formatTime(generatedAt),
	}
	manifestJSON, err := canonicalJSON(manifest)
	if err != nil {
		return ResumeResult{}, fmt.Errorf("sess: canonical resume manifest: %w", err)
	}
	return ResumeResult{Manifest: manifest, ManifestJSON: manifestJSON, TailJSONL: export.EventsJSONL}, nil
}

// ParseResumeManifest decodes a resume manifest and requires it to be in
// canonical JCS form, so a re-encoded or hand-edited manifest is rejected
// instead of silently trusted.
func ParseResumeManifest(data []byte) (ResumeManifest, error) {
	var m ResumeManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return ResumeManifest{}, fmt.Errorf("%w: resume manifest is not valid JSON: %v", ErrInvalidResume, err)
	}
	if m.Kind != ResumeManifestKind || m.SchemaVersion != SchemaVersion || m.SessionID == "" ||
		m.Source.Runtime == "" || m.Target.Runtime == "" || m.Source.Runtime == m.Target.Runtime ||
		m.BoundarySeq != m.ToSeq || m.ToSeq < m.FromSeq || m.ResumePolicy == "" ||
		m.Canonicalization != CanonicalizationJCS || m.GeneratedAt == "" || m.TailSHA256 == "" {
		return ResumeManifest{}, fmt.Errorf("%w: resume manifest fields are inconsistent", ErrInvalidResume)
	}
	canonical, err := canonicalJSON(m)
	if err != nil {
		return ResumeManifest{}, fmt.Errorf("sess: canonical resume manifest: %w", err)
	}
	if !bytes.Equal(canonical, data) {
		return ResumeManifest{}, fmt.Errorf("%w: resume manifest is not canonical JCS", ErrInvalidResume)
	}
	return m, nil
}

// VerifyResumeManifest checks a parsed manifest against the tail bytes it
// claims to hand over: hash, event count and boundary shape. It does not
// fetch anything; the caller supplies the tail it actually received.
func VerifyResumeManifest(m ResumeManifest, tailJSONL []byte) error {
	if m.Kind != ResumeManifestKind || m.SchemaVersion != SchemaVersion {
		return fmt.Errorf("%w: unsupported resume manifest kind/version", ErrInvalidResume)
	}
	if m.Source.Runtime == "" || m.Target.Runtime == "" || m.Source.Runtime == m.Target.Runtime {
		return fmt.Errorf("%w: resume manifest source/target runtimes are invalid", ErrInvalidResume)
	}
	if m.BoundarySeq != m.ToSeq || m.ToSeq < m.FromSeq {
		return fmt.Errorf("%w: resume manifest boundary/range are inconsistent", ErrInvalidResume)
	}
	if sha256Hex(tailJSONL) != m.TailSHA256 {
		return fmt.Errorf("%w: tail_sha256 mismatch", ErrResumeMismatch)
	}
	count := 0
	if len(tailJSONL) > 0 {
		lines := bytes.Split(bytes.TrimSuffix(tailJSONL, []byte("\n")), []byte("\n"))
		count = len(lines)
		for _, line := range lines {
			if !json.Valid(line) {
				return fmt.Errorf("%w: tail line is not valid JSON", ErrResumeMismatch)
			}
		}
	}
	if count != m.EventCount {
		return fmt.Errorf("%w: event_count %d does not match tail lines %d", ErrResumeMismatch, m.EventCount, count)
	}
	if m.EventCount == 0 && (m.FromSeq != 0 || m.ToSeq != 0) {
		return fmt.Errorf("%w: empty resume manifest must use range 0,0", ErrResumeMismatch)
	}
	return nil
}
