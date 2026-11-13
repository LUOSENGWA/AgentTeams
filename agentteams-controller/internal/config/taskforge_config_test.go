package config

import (
	"testing"
	"time"
)

func TestLoadConfigTaskForge(t *testing.T) {
	t.Setenv("AGENTTEAMS_TASKFORGE_URL", "http://taskforge:8099")
	t.Setenv("AGENTTEAMS_TASKFORGE_CLAIMS_SECRET", "0123456789abcdef")
	t.Setenv("AGENTTEAMS_TASKFORGE_TIMEOUT", "5s")
	cfg := LoadConfig()
	if cfg.TaskForgeURL != "http://taskforge:8099" || cfg.TaskForgeClaimsSecret != "0123456789abcdef" || cfg.TaskForgeTimeout != 5*time.Second {
		t.Fatalf("taskforge config = %+v", cfg)
	}
}

func TestLoadConfigTaskForgeValidation(t *testing.T) {
	cases := []struct {
		name    string
		url     string
		secret  string
		timeout string
	}{
		{name: "invalid url", url: "ftp://x", secret: "0123456789abcdef"},
		{name: "short secret", url: "http://x", secret: "short"},
		{name: "bad timeout", url: "http://x", secret: "0123456789abcdef", timeout: "nope"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AGENTTEAMS_TASKFORGE_URL", tc.url)
			t.Setenv("AGENTTEAMS_TASKFORGE_CLAIMS_SECRET", tc.secret)
			t.Setenv("AGENTTEAMS_TASKFORGE_TIMEOUT", tc.timeout)
			defer func() {
				if recover() == nil {
					t.Fatal("expected LoadConfig to panic")
				}
			}()
			_ = LoadConfig()
		})
	}
}
