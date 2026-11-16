package task

// Route is one internal HTTP route registered by Handler.RegisterAt.
type Route struct {
	Method  string
	Pattern string
}

// Routes is the static side of the catalog<->mux drift gate: the operation
// catalog (internal/kernel/operations) must map every operation onto one of
// these routes, and every route here must be either catalogued or listed as an
// explicit test exemption. Keep it in lockstep with RegisterAt.
var Routes = []Route{
	{Method: "GET", Pattern: "/internal/v1/approvals"},
	{Method: "GET", Pattern: "/internal/v1/approvals/{id}"},
	{Method: "POST", Pattern: "/internal/v1/approvals/{id}"},
	{Method: "POST", Pattern: "/internal/v1/approvals/{id}/decide"},
	{Method: "GET", Pattern: "/internal/v1/events"},
	{Method: "POST", Pattern: "/internal/v1/events"},
	{Method: "GET", Pattern: "/internal/v1/healthz"},
	{Method: "GET", Pattern: "/internal/v1/imports"},
	{Method: "GET", Pattern: "/internal/v1/imports/{id}"},
	{Method: "GET", Pattern: "/internal/v1/imports/{id}/conflicts"},
	{Method: "POST", Pattern: "/internal/v1/imports/legacy"},
	{Method: "POST", Pattern: "/internal/v1/imports/{id}/rollback"},
	{Method: "GET", Pattern: "/internal/v1/loops"},
	{Method: "POST", Pattern: "/internal/v1/loops"},
	{Method: "GET", Pattern: "/internal/v1/loops/{name}"},
	{Method: "POST", Pattern: "/internal/v1/loops/{id}/pause"},
	{Method: "POST", Pattern: "/internal/v1/loops/{id}/resume"},
	{Method: "POST", Pattern: "/internal/v1/loops/{id}/trigger"},
	{Method: "GET", Pattern: "/internal/v1/loops/{id}/occurrences"},
	{Method: "GET", Pattern: "/internal/v1/loops/{id}/iterations"},
	{Method: "GET", Pattern: "/internal/v1/occurrences/{id}"},
	{Method: "GET", Pattern: "/internal/v1/projects"},
	{Method: "POST", Pattern: "/internal/v1/projects"},
	{Method: "GET", Pattern: "/internal/v1/projects/{uid}"},
	{Method: "POST", Pattern: "/internal/v1/projects/{uid}/pause"},
	{Method: "POST", Pattern: "/internal/v1/projects/{uid}/resume"},
	{Method: "POST", Pattern: "/internal/v1/projects/{uid}/complete"},
	{Method: "POST", Pattern: "/internal/v1/projects/{uid}/replan"},
	{Method: "POST", Pattern: "/internal/v1/tasks/{id}/progress"},
	{Method: "POST", Pattern: "/internal/v1/projects/{uid}/cancel"},
	{Method: "GET", Pattern: "/internal/v1/projects/{uid}/acl"},
	{Method: "PUT", Pattern: "/internal/v1/projects/{uid}/acl"},
	{Method: "GET", Pattern: "/internal/v1/tasks"},
	{Method: "POST", Pattern: "/internal/v1/tasks"},
	{Method: "GET", Pattern: "/internal/v1/tasks/{id}"},
	{Method: "POST", Pattern: "/internal/v1/tasks/{id}/claim"},
	{Method: "POST", Pattern: "/internal/v1/tasks/{id}/reassign"},
	{Method: "POST", Pattern: "/internal/v1/tasks/{id}/renew"},
	{Method: "POST", Pattern: "/internal/v1/tasks/{id}/attention"},
	{Method: "GET", Pattern: "/internal/v1/tasks/{id}/attention"},
	{Method: "POST", Pattern: "/internal/v1/tasks/{id}/reviews"},
	{Method: "GET", Pattern: "/internal/v1/tasks/{id}/reviews"},
	{Method: "GET", Pattern: "/internal/v1/tasks/{id}/timeline"},
	{Method: "POST", Pattern: "/internal/v1/tasks/{id}/checkpoints"},
	{Method: "GET", Pattern: "/internal/v1/tasks/{id}/checkpoints"},
	{Method: "GET", Pattern: "/internal/v1/tasks/{id}/checkpoints/{cid}"},
	{Method: "POST", Pattern: "/internal/v1/tasks/{id}/checkpoints/{cid}"},
	{Method: "POST", Pattern: "/internal/v1/tasks/{id}/artifacts"},
	{Method: "GET", Pattern: "/internal/v1/tasks/{id}/artifacts"},
	{Method: "POST", Pattern: "/internal/v1/tasks/{id}/approvals"},
	{Method: "POST", Pattern: "/internal/v1/tasks/{id}/unblock"},
	{Method: "POST", Pattern: "/internal/v1/tasks/{id}/{action}"},
	{Method: "GET", Pattern: "/internal/v1/workflows/templates"},
	{Method: "POST", Pattern: "/internal/v1/workflows/templates"},
	{Method: "GET", Pattern: "/internal/v1/workflows/{uid}"},
	{Method: "POST", Pattern: "/internal/v1/workflows/{uid}/sync"},
	{Method: "POST", Pattern: "/internal/v1/workflows/{uid}/approvals"},
	{Method: "GET", Pattern: "/internal/v1/workflows/{uid}/approvals"},
	{Method: "POST", Pattern: "/internal/v1/workflows/{uid}/checkpoints"},
	{Method: "GET", Pattern: "/internal/v1/workflows/{uid}/checkpoints"},
}
