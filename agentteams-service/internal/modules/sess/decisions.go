package sess

// Session-plane decision record (T-61, approved 2026-12-27).
//
// Local session-plane IDs D1-D12 are the numbering of the D1-D12 decision
// sheet (方案-会话平面-D1-D12决策说明-详细版-20261221). D1 and D2 were
// confirmed earlier (2026-12-14 / 2026-12-21). D3-D12 were approved on
// 2026-12-27 as the A vector and are recorded here under the next free
// global decision numbers, D155-D164 (the global ledger's last entry
// before this allocation was D154). This table is the code-side record;
// the enforceable defaults in defaults.go / retention.go must agree with
// it (see decisions_test.go).
type SessionPlaneDecision struct {
	GlobalD string // Global decision ledger number, e.g. "D155".
	LocalID string // Session-plane local ID, e.g. "D3".
	Option  string // Approved option letter: "A", "B", or "C".
	Summary string // Approved meaning, in one line.
}

// SessionPlaneDecisions is the approved D3-D12 vector, in local-ID order.
var SessionPlaneDecisions = []SessionPlaneDecision{
	{GlobalD: "D155", LocalID: "D3", Option: "A", Summary: "PC unchanged: no transcript store/route in PowerContext; session events stay in the sess schema."},
	{GlobalD: "D156", LocalID: "D4", Option: "A", Summary: "Implement in the AT fork first; evaluate an upstream RFC/PR only after M2. No PC upstream change."},
	{GlobalD: "D157", LocalID: "D5", Option: "B", Summary: "Resume with a tail plus explicit omissions (never a silent truncation)."},
	{GlobalD: "D158", LocalID: "D6", Option: "A", Summary: "E2EE rooms are metadata-only by default; decrypted plaintext is never stored."},
	{GlobalD: "D159", LocalID: "D7", Option: "A", Summary: "Default readers are L1 plus task/session participants; worker reads its own session. No whole-team default."},
	{GlobalD: "D160", LocalID: "D8", Option: "A", Summary: "90 days hot then archive; 30-day soft-delete recovery window; legal hold is never auto-deleted."},
	{GlobalD: "D161", LocalID: "D9", Option: "A", Summary: "Deployments without a service DB do not support the session plane; degrade honestly to native-only, no shadow authority."},
	{GlobalD: "D162", LocalID: "D10", Option: "A", Summary: "No automatic import of sessions into PC memory; only an explicit handoff may write a bounded summary."},
	{GlobalD: "D163", LocalID: "D11", Option: "C", Summary: "Pi is deferred from M2 (no session registration / native_ref / transcript endpoint yet); QwenPaw + DSH first."},
	{GlobalD: "D164", LocalID: "D12", Option: "A", Summary: "Grants are human/team reader-only; export stays L1/owner only; no session-level grant or exporter role."},
}

// SessionPlaneDecisionByGlobal returns the decision recorded under a
// global decision number (e.g. "D158"), or ok=false if there is none.
func SessionPlaneDecisionByGlobal(globalD string) (SessionPlaneDecision, bool) {
	for _, d := range SessionPlaneDecisions {
		if d.GlobalD == globalD {
			return d, true
		}
	}
	return SessionPlaneDecision{}, false
}

// SessionPlaneDecisionByLocal returns the decision recorded under a
// local session-plane ID (e.g. "D6"), or ok=false if there is none.
func SessionPlaneDecisionByLocal(localID string) (SessionPlaneDecision, bool) {
	for _, d := range SessionPlaneDecisions {
		if d.LocalID == localID {
			return d, true
		}
	}
	return SessionPlaneDecision{}, false
}
