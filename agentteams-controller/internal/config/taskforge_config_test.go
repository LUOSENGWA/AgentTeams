package config

import (
	"testing"
)

func TestLoadConfigTaskForgeProjectCreateCutover(t *testing.T) {
	cfg := LoadConfig()
	if cfg.TaskForgeProjectCreateCutover {
		t.Fatal("project-create cutover must default to false")
	}
	t.Setenv("AGENTTEAMS_TASKFORGE_PROJECT_CREATE_CUTOVER", "true")
	if !LoadConfig().TaskForgeProjectCreateCutover {
		t.Fatal("AGENTTEAMS_TASKFORGE_PROJECT_CREATE_CUTOVER=true did not enable the project-create cutover")
	}
}
