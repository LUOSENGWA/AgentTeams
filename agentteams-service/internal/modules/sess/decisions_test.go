package sess

import "testing"

// The approved T-61 vector must stay exactly D3=A, D4=A, D5=B, D6=A,
// D7=A, D8=A, D9=A, D10=A, D11=C, D12=A under global numbers D155-D164.
func TestSessionPlaneDecisionVector(t *testing.T) {
	want := map[string]string{
		"D155": "A", "D156": "A", "D157": "B", "D158": "A", "D159": "A",
		"D160": "A", "D161": "A", "D162": "A", "D163": "C", "D164": "A",
	}
	if len(SessionPlaneDecisions) != len(want) {
		t.Fatalf("SessionPlaneDecisions has %d entries, want %d", len(SessionPlaneDecisions), len(want))
	}
	for i, d := range SessionPlaneDecisions {
		if d.GlobalD != "D"+itoa(155+i) {
			t.Fatalf("entry %d GlobalD=%q, want D%d", i, d.GlobalD, 155+i)
		}
		if d.LocalID != "D"+itoa(3+i) {
			t.Fatalf("entry %d LocalID=%q, want D%d", i, d.LocalID, 3+i)
		}
		if got := want[d.GlobalD]; d.Option != got {
			t.Fatalf("%s option=%q, want %q", d.GlobalD, d.Option, got)
		}
		if d.Summary == "" {
			t.Fatalf("%s has empty summary", d.GlobalD)
		}
		byGlobal, ok := SessionPlaneDecisionByGlobal(d.GlobalD)
		if !ok || byGlobal != d {
			t.Fatalf("lookup by global %s failed: %+v ok=%v", d.GlobalD, byGlobal, ok)
		}
		byLocal, ok := SessionPlaneDecisionByLocal(d.LocalID)
		if !ok || byLocal != d {
			t.Fatalf("lookup by local %s failed: %+v ok=%v", d.LocalID, byLocal, ok)
		}
	}
	if _, ok := SessionPlaneDecisionByGlobal("D154"); ok {
		t.Fatal("D154 is a pre-existing unrelated decision and must not be in this table")
	}
	if _, ok := SessionPlaneDecisionByLocal("D1"); ok {
		t.Fatal("D1/D2 predate this allocation and are not re-numbered here")
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// Enforceable defaults must agree with the approved vector, not merely
// coexist with it: changing a default without re-deciding breaks this test.
func TestSessionPlaneDefaultsAgreeWithVector(t *testing.T) {
	if DefaultResumePolicy != "tail_with_omissions" { // D157 / D5=B
		t.Fatalf("DefaultResumePolicy=%q, want tail_with_omissions (D157)", DefaultResumePolicy)
	}
	if DefaultE2EEPolicy != ContentModeMetadataOnly { // D158 / D6=A
		t.Fatalf("DefaultE2EEPolicy=%q, want metadata_only (D158)", DefaultE2EEPolicy)
	}
	if DefaultVisibilityPolicy != "l1_task_participants" { // D159 / D7=A
		t.Fatalf("DefaultVisibilityPolicy=%q, want l1_task_participants (D159)", DefaultVisibilityPolicy)
	}
	if DefaultRetentionPolicy != "hot_90d_archive" || DefaultRetentionDays != 90 || DefaultSoftDeleteGraceDays != 30 { // D160 / D8=A
		t.Fatalf("retention defaults=%q/%d/%d, want hot_90d_archive/90/30 (D160)", DefaultRetentionPolicy, DefaultRetentionDays, DefaultSoftDeleteGraceDays)
	}
	if DefaultLiteMode != "native_only" { // D161 / D9=A
		t.Fatalf("DefaultLiteMode=%q, want native_only (D161)", DefaultLiteMode)
	}
	if DefaultPCMemoryImport != "off" { // D162 / D10=A
		t.Fatalf("DefaultPCMemoryImport=%q, want off (D162)", DefaultPCMemoryImport)
	}
	if DefaultPiM2Scope != "deferred" { // D163 / D11=C
		t.Fatalf("DefaultPiM2Scope=%q, want deferred (D163)", DefaultPiM2Scope)
	}
	if DefaultGrantPolicy != "reader_only" { // D164 / D12=A
		t.Fatalf("DefaultGrantPolicy=%q, want reader_only (D164)", DefaultGrantPolicy)
	}
}
