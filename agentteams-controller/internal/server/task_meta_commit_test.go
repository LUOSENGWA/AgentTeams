package server

import (
	"encoding/json"
	"testing"
)

// #1471: the task meta conditional commit is the task-level counterpart of
// the project meta commit (#1402). A worker write-back mirrors the WHOLE task
// record, so the Controller's cancellation (status=cancelled plus its fields
// and the resolved continuation) must be server-owned, and the commit must be
// bound to the version the caller read.

const taskMetaKey = "teams/alpha-team/shared/tasks/t1/meta.json"

func TestSameJSONValueObjectOrder(t *testing.T) {
	for _, tc := range []struct {
		name, a, b string
		want       bool
	}{
		{"object order", `{"verdict":"pass","reviewer":"leader"}`, `{"reviewer":"leader","verdict":"pass"}`, true},
		{"nested order", `{"scorecard":{"b":2,"a":1}}`, ` { "scorecard": {"a":1,"b":2} } `, true},
		{"changed verdict", `{"verdict":"pass"}`, `{"verdict":"fail"}`, false},
		{"array order", `[1,2]`, `[2,1]`, false},
		{"large integers", `9007199254740992`, `9007199254740993`, false},
		{"value type", `1`, `"1"`, false},
		{"trailing JSON", `1 2`, `1`, false},
		{"malformed", `{`, `{`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sameJSONValue(json.RawMessage(tc.a), json.RawMessage(tc.b)); got != tc.want {
				t.Fatalf("sameJSONValue(%s, %s)=%v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}
