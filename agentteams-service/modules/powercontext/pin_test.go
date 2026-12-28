package powercontext

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestPowerContextPin164AfterLivePlanB pins the 1.6.4 release across
// manifest, lock, and both Dockerfiles. The 1.6.3 -> 1.6.4 move was made
// via Plan B on the live instance (state/r1-2/evidence/t61-pc164-live-20261228):
// backup + archive export of the live v1_6_3 DB, direct build of a new
// empty DB at v1_6_4, archive restore, and table-by-table fidelity
// comparison. The live v1_6_3 DB is retained untouched as rollback.
func TestPowerContextPin164AfterLivePlanB(t *testing.T) {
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
	if m.Version != "1.6.4" {
		t.Fatalf("manifest version = %q, want 1.6.4", m.Version)
	}
	lock, err := os.ReadFile("powercontext.lock")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lock), `version = "1.6.4"`) ||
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
		if len(got) != 2 || got[1] != "1.6.4" {
			t.Fatalf("%s POWERCONTEXT_VERSION = %v, want 1.6.4", dockerfile, got)
		}
	}
}
