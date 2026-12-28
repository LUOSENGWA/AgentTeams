package server

// Route ownership for the public project-create route.
//
// Gateway configuration (TaskForgeURL + TASKFORGE_CLAIMS_SECRET) only
// constructs the gateway; it never changes the owner of an existing public
// route by itself. The explicit cutover flag AND a constructed gateway are
// both required. This keeps "flag-only" and "gateway-only" combinations on
// the legacy handler and guarantees the route always has exactly one owner
// (no 404 gaps, no duplicate registrations that panic the ServeMux).

// taskForgeOwnsProjectCreate reports whether POST /api/v1/projects is owned
// by the TaskForge gateway (service create transaction) instead of the
// legacy projh.CreateProject handler.
func taskForgeOwnsProjectCreate(deps ServerDeps) bool {
	return deps.TaskForgeProjectCreateCutover && deps.TaskForgeGateway != nil
}
