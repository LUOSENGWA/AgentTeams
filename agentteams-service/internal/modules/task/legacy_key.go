package task

// projectKeyMaxRunes bounds projects.project_key (VARCHAR(128), widened by
// migration 0039 because the real legacy corpus has project ids up to 70
// chars). Legacy titles used as a fallback key can be longer, so clamp them
// rune-safely instead of failing the whole import batch.
const projectKeyMaxRunes = 128

func clampProjectKey(key string) string {
	r := []rune(key)
	if len(r) <= projectKeyMaxRunes {
		return key
	}
	return string(r[:projectKeyMaxRunes])
}

// legacyProjectKey resolves the project key of one legacy image, preferring
// project_id (design 28 §7.1) and falling back to title for task-only images.
func legacyProjectKey(legacy map[string]any) string {
	key := metaString(legacy, "project_id")
	if key == "" {
		key = metaString(legacy, "title")
	}
	return clampProjectKey(key)
}
