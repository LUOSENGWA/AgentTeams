package supervisor

import (
	"testing"
	"time"
)

func TestProxyLimitsBodyLimit(t *testing.T) {
	cases := []struct {
		name string
		lim  ProxyLimits
		path string
		want int64
	}{
		{"default", ProxyLimits{}, "/internal/v1/tasks", 8 << 20},
		{"module cap", ProxyLimits{MaxBody: 1 << 20}, "/internal/v1/tasks", 1 << 20},
		{"route override", ProxyLimits{MaxBody: 1 << 20, RouteMaxBody: map[string]int64{"/internal/v1/uploads/": 64 << 20}}, "/internal/v1/uploads/x", 64 << 20},
		{"longest prefix wins", ProxyLimits{RouteMaxBody: map[string]int64{"/internal/v1/": 2 << 20, "/internal/v1/uploads/": 32 << 20}}, "/internal/v1/uploads/y", 32 << 20},
		{"no match falls back", ProxyLimits{RouteMaxBody: map[string]int64{"/internal/v1/uploads/": 32 << 20}}, "/internal/v1/tasks", 8 << 20},
	}
	for _, tc := range cases {
		if got := tc.lim.bodyLimit(tc.path); got != tc.want {
			t.Fatalf("%s: limit(%q) = %d want %d", tc.name, tc.path, got, tc.want)
		}
	}
	if (ProxyLimits{Timeout: time.Second}).Timeout != time.Second {
		t.Fatal("timeout field")
	}
}
