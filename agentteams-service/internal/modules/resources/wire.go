package resources

import "net/http"

// The kernel wiring builds the public /api/v1/workers face by wrapping each
// native route with the identity middleware. These accessors expose the
// handler funcs without making the unexported methods part of the package
// API; Register (used by tests) stays the unwrapped form.
//
// PUT / DELETE are served by Proxy (transparent controller proxy, D110),
// not by the native handler set.

// CreateHTTP serves POST /api/v1/workers.
func (h *Handler) CreateHTTP() http.HandlerFunc { return h.createWorker }

// ListHTTP serves GET /api/v1/workers.
func (h *Handler) ListHTTP() http.HandlerFunc { return h.listWorkers }

// GetHTTP serves GET /api/v1/workers/{name}.
func (h *Handler) GetHTTP() http.HandlerFunc { return h.getWorker }
