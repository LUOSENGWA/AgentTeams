package athpext

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ValidateExternalManagedProfile checks the ATHP external-managed contract
// for the KB W3 and TRACE readback gaps (T-57, map §2.2 item 32). It guards
// the subset of the ATHP profile shape that external-managed agents own:
//
//   - harness.deploymentModes must include "external-managed";
//   - harness.deploymentModes must not include "managed-image" (an
//     external-managed agent runs on the operator host, not in a
//     platform-managed container);
//   - capabilities.knowledge.state == "verified" requires a "run" evidence
//     entry proving the harness-side KB W3 tools (memory_search /
//     memory_remember) were read back live; a platform-face (API/UI)
//     declaration alone stays "declared";
//   - capabilities.trace.state == "verified" requires a "run" evidence
//     entry proving an external TRACE readback; audit events alone
//     (actor / on_behalf_of, no OTel export) stay "not_verified".
//
// "declared" / "not_verified" are honest states and pass; only an
// unsupported "verified" claim is rejected. This is a contract guard, not
// a full ATHP schema validator: the athp-sdk conformance kit remains the
// full schema authority. Unknown fields are ignored.
func ValidateExternalManagedProfile(data []byte) error {
	doc, err := parseProfile(data)
	if err != nil {
		return err
	}
	hasExternal := false
	for _, m := range doc.Harness.DeploymentModes {
		switch m {
		case "external-managed":
			hasExternal = true
		case "managed-image":
			return fmt.Errorf("athpext profile: deploymentModes must not include managed-image for an external-managed agent")
		}
	}
	if !hasExternal {
		return fmt.Errorf("athpext profile: harness.deploymentModes must include external-managed")
	}
	knowledge, ok := doc.Capabilities["knowledge"]
	if !ok {
		return fmt.Errorf("athpext profile: capabilities.knowledge is required")
	}
	if knowledge.State == "verified" && !hasEvidence(knowledge.Evidence, "w3", "memory_search", "memory_remember") {
		return fmt.Errorf("athpext profile: capabilities.knowledge verified requires KB W3 harness-side readback evidence (memory_search/memory_remember)")
	}
	trace, ok := doc.Capabilities["trace"]
	if !ok {
		return fmt.Errorf("athpext profile: capabilities.trace is required")
	}
	if trace.State == "verified" && !hasEvidence(trace.Evidence, "trace readback", "trace_readback") {
		return fmt.Errorf("athpext profile: capabilities.trace verified requires TRACE readback evidence")
	}
	return nil
}

// PendingReadbacks reports which of the T-57 readbacks are still open for a
// profile that passes ValidateExternalManagedProfile: "KB W3" when
// capabilities.knowledge is not verified, "TRACE" when capabilities.trace
// is not verified. An empty result means both readbacks have run evidence.
func PendingReadbacks(data []byte) ([]string, error) {
	doc, err := parseProfile(data)
	if err != nil {
		return nil, err
	}
	var pending []string
	if knowledge, ok := doc.Capabilities["knowledge"]; !ok || knowledge.State != "verified" {
		pending = append(pending, "KB W3")
	}
	if trace, ok := doc.Capabilities["trace"]; !ok || trace.State != "verified" {
		pending = append(pending, "TRACE")
	}
	return pending, nil
}

type capability struct {
	State    string `json:"state"`
	Evidence []struct {
		Kind string `json:"kind"`
		Ref  string `json:"ref"`
		Note string `json:"note"`
	} `json:"evidence"`
}

func parseProfile(data []byte) (struct {
	Harness      struct {
		DeploymentModes []string `json:"deploymentModes"`
	} `json:"harness"`
	Capabilities map[string]capability `json:"capabilities"`
}, error) {
	var doc struct {
		Harness struct {
			DeploymentModes []string `json:"deploymentModes"`
		} `json:"harness"`
		Capabilities map[string]capability `json:"capabilities"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return doc, fmt.Errorf("athpext profile: invalid JSON: %w", err)
	}
	return doc, nil
}

// hasEvidence reports whether any "run" evidence entry mentions one of the
// given markers (case-insensitive) in its ref or note.
func hasEvidence(entries []struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
	Note string `json:"note"`
}, markers ...string) bool {
	for _, e := range entries {
		if e.Kind != "run" {
			continue
		}
		text := strings.ToLower(e.Ref + " " + e.Note)
		for _, m := range markers {
			if strings.Contains(text, strings.ToLower(m)) {
				return true
			}
		}
	}
	return false
}
