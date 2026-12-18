package server

import (
	"bytes"
	"encoding/json"
	"net/http"
)

type bufferedHTTPResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newBufferedHTTPResponse() *bufferedHTTPResponse {
	return &bufferedHTTPResponse{header: make(http.Header)}
}

func (w *bufferedHTTPResponse) Header() http.Header {
	return w.header
}

func (w *bufferedHTTPResponse) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *bufferedHTTPResponse) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(p)
}

func (w *bufferedHTTPResponse) statusCode() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *bufferedHTTPResponse) writeTo(dst http.ResponseWriter) {
	for key, values := range w.header {
		for _, value := range values {
			dst.Header().Add(key, value)
		}
	}
	dst.Header().Del("Content-Length")
	dst.WriteHeader(w.statusCode())
	_, _ = dst.Write(w.body.Bytes())
}

// withTaskForgeNotifications overlays the controller's handoff notice on the
// flat TaskForge task view. TaskForge stays the owner of the route and of all
// task fields; the added notifications field is additive so existing task
// consumers keep their shape.
func (h *ProjectHandler) withTaskForgeNotifications(next http.Handler) http.Handler {
	if h == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream := newBufferedHTTPResponse()
		next.ServeHTTP(upstream, r)
		if upstream.statusCode() != http.StatusOK || upstream.body.Len() == 0 {
			upstream.writeTo(w)
			return
		}
		var task map[string]json.RawMessage
		if json.Unmarshal(upstream.body.Bytes(), &task) != nil {
			upstream.writeTo(w)
			return
		}
		var kind string
		if raw, ok := task["task_kind"]; !ok || json.Unmarshal(raw, &kind) != nil || kind != "main" {
			upstream.writeTo(w)
			return
		}
		view := newBufferedHTTPResponse()
		h.GetTaskResource(view, r)
		if view.statusCode() != http.StatusOK {
			upstream.writeTo(w)
			return
		}
		var resource struct {
			Task struct {
				Notifications map[string]json.RawMessage `json:"notifications"`
			} `json:"task"`
		}
		if json.Unmarshal(view.body.Bytes(), &resource) != nil || len(resource.Task.Notifications) == 0 {
			upstream.writeTo(w)
			return
		}
		notifications := map[string]json.RawMessage{}
		if raw := task["notifications"]; len(raw) > 0 {
			_ = json.Unmarshal(raw, &notifications)
		}
		for key, value := range resource.Task.Notifications {
			notifications[key] = value
		}
		encoded, err := json.Marshal(notifications)
		if err != nil {
			upstream.writeTo(w)
			return
		}
		task["notifications"] = encoded
		body, err := json.Marshal(task)
		if err != nil {
			upstream.writeTo(w)
			return
		}
		upstream.body.Reset()
		upstream.body.Write(body)
		upstream.writeTo(w)
	})
}
