package powercontext

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestPowerContextPinStays163UntilJournalEvidence pins the 1.6.3 release
// across manifest, lock, and both Dockerfiles. PC 1.6.4 (managed DB schema
// v1_6_3 -> v1_6_4) may only replace this pin once the live DB has a
// db-migrate evidence journal: without it, `db-migrate plan` is blocked by
// `recovery_required: The original external maintenance evidence is
// missing` (see state/r1-2/evidence/t61-pc164-20261227). Bump all four
// together, and only with that evidence recorded.
func TestPowerContextPinStays163UntilJournalEvidence(t *testing.T) {
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Version string `json:"version"`
		Source  struct {
			ArtifactSHA256 string `json:"artifact_sha256"`
		} `json:"source"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Version != "1.6.3" {
		t.Fatalf("manifest version = %q, want 1.6.3", m.Version)
	}
	lock, err := os.ReadFile("powercontext.lock")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lock), `version = "1.6.3"`) ||
		!strings.Contains(string(lock), "artifact_sha256 = \""+m.Source.ArtifactSHA256+"\"") {
		t.Fatalf("powercontext.lock disagrees with manifest:\n%s", lock)
	}
	arg := regexp.MustCompile(`(?m)^ARG POWERCONTEXT_VERSION=(\S+)$`)
	for _, dockerfile := range []string{"../../Dockerfile", "../../Dockerfile.powercontext"} {
		data, err := os.ReadFile(dockerfile)
		if err != nil {
			t.Fatal(err)
		}
		got := arg.FindStringSubmatch(string(data))
		if len(got) != 2 || got[1] != "1.6.3" {
			t.Fatalf("%s POWERCONTEXT_VERSION = %v, want 1.6.3", dockerfile, got)
		}
	}
}
