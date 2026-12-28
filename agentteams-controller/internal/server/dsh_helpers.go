package server

// Small helpers shared by the DSH plugin handler (worker_dsh_plugins.go)
// and the ReMe replay injection (worker_reme_replay.go), ported from
// HEAD status_pusher.go / worker_dsh_entry_surface.go, which are not
// part of this base.

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"time"
)

func trimTrailingSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}

func newPushID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return hex.EncodeToString(b[:])
}
