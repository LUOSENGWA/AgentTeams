package innetwork

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ValidateInNetworkProfile checks the ATHP profile invariants for an
// in-network agent (Phase 3, T-06). It validates the subset of the
// ATHP profile shape that the in-network contract owns:
//
//   - harness.deploymentModes must include "in-network";
//   - harness.deploymentModes must not include "managed-image"
//     (an in-network agent is not a controller-managed container);
//   - capabilities.matrix.conditions must declare outbound
//     consumption (outbound long-poll / task-room consumption);
//   - capabilities.health must not claim "verified" via a managed
//     harness-health endpoint (in-network health is the optional
//     GET /health probe; unreachable means unknown, not verified);
//   - roles must not grant manager/leader (external agents never
//     approve or lead; roles are worker/assistant only).
//
// This is a contract guard, not a full ATHP schema validator: the
// athp-sdk conformance kit remains the full schema authority. Unknown
// fields are ignored so a profile can carry additional ATHP areas.
func ValidateInNetworkProfile(data []byte) error {
	var doc struct {
		Harness struct {
			DeploymentModes []string `json:"deploymentModes"`
		} `json:"harness"`
		Roles map[string]struct {
			State string `json:"state"`
		} `json:"roles"`
		Capabilities map[string]struct {
			State      string   `json:"state"`
			Conditions []string `json:"conditions"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("innetwork profile: invalid JSON: %w", err)
	}
	hasInNetwork := false
	for _, m := range doc.Harness.DeploymentModes {
		switch m {
		case "in-network":
			hasInNetwork = true
		case "managed-image":
			return fmt.Errorf("innetwork profile: deploymentModes must not include managed-image")
		}
	}
	if !hasInNetwork {
		return fmt.Errorf("innetwork profile: harness.deploymentModes must include in-network")
	}
	matrix, ok := doc.Capabilities["matrix"]
	if !ok {
		return fmt.Errorf("innetwork profile: capabilities.matrix is required")
	}
	outbound := false
	for _, cond := range matrix.Conditions {
		if strings.Contains(strings.ToLower(cond), "outbound") {
			outbound = true
		}
	}
	if !outbound {
		return fmt.Errorf("innetwork profile: capabilities.matrix.conditions must declare outbound task-room consumption")
	}
	if health, ok := doc.Capabilities["health"]; ok && health.State == "verified" {
		for _, cond := range health.Conditions {
			if strings.Contains(strings.ToLower(cond), "harness-health") {
				return fmt.Errorf("innetwork profile: health must not claim verified via harness-health")
			}
		}
	}
	for role, v := range doc.Roles {
		if (role == "manager" || role == "leader") && v.State == "verified" {
			return fmt.Errorf("innetwork profile: role %s must not be verified for an in-network agent", role)
		}
	}
	return nil
}
