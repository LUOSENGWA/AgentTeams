package sess

// Approved session-plane policy defaults (T-61, 2026-12-27; global
// D155-D164, see decisions.go). Each constant below is the enforceable
// form of one approved D3-D12 choice; decisions_test.go pins the pair.
const (
	// D157 (D5=B): resume defaults to a tail plus explicit omissions.
	DefaultResumePolicy = "tail_with_omissions"
	// D158 (D6=A): E2EE sessions are metadata-only by default; plaintext
	// opt-in is intentionally not implemented (see resolveContentMode).
	DefaultE2EEPolicy = ContentModeMetadataOnly
	// D159 (D7=A): default readers are L1 plus task participants.
	// Visibility columns/tags are present; enforcement is a later slice.
	DefaultVisibilityPolicy = "l1_task_participants"
	// D160 (D8=A): 90 days hot; RetentionPolicy.HotDays is the knob.
	DefaultRetentionPolicy = "hot_90d_archive"
	// D161 (D9=A): without a service DB, degrade honestly to native-only;
	// never create a second local authority.
	DefaultLiteMode = "native_only"
	// D162 (D10=A): no automatic transcript/summary import into PC memory.
	DefaultPCMemoryImport = "off"
	// D163 (D11=C): Pi remains deferred until its session registration
	// probe is available.
	DefaultPiM2Scope = "deferred"
	// D164 (D12=A): grants stay reader-only (human/team); exporter is
	// not opened.
	DefaultGrantPolicy = "reader_only"
)
