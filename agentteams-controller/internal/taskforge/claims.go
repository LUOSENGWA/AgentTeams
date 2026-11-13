package taskforge

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

type ActorType string

const (
	ActorHuman   ActorType = "human"
	ActorWorker  ActorType = "worker"
	ActorManager ActorType = "manager"
	ActorLeader  ActorType = "leader"
	ActorSystem  ActorType = "system"
)

type Claims struct {
	ActorType  ActorType
	ActorID    string
	OnBehalfOf string
	TeamID     string
	RequestID  string
	TraceID    string
	TokenJTI   string
	IssuedAt   int64
}

var (
	ErrClaimsExpired     = errors.New("taskforge: claims expired")
	ErrInvalidSignature  = errors.New("taskforge: invalid claims signature")
	ErrClaimsClockWindow = errors.New("taskforge: claims issued outside the clock window")
	ErrInvalidClaims     = errors.New("taskforge: invalid claims")
)

func (c Claims) Canonical() string {
	return fmt.Sprintf("v1\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n%d",
		c.ActorType, c.ActorID, c.OnBehalfOf, c.TeamID, c.RequestID, c.TraceID, c.TokenJTI, c.IssuedAt)
}

func (c Claims) Validate() error {
	for _, field := range []string{string(c.ActorType), c.ActorID, c.OnBehalfOf, c.TeamID, c.RequestID, c.TraceID, c.TokenJTI} {
		if strings.ContainsAny(field, "\r\n") {
			return ErrInvalidClaims
		}
	}
	if c.ActorID == "" {
		return fmt.Errorf("%w: actor id is required", ErrInvalidClaims)
	}
	return nil
}

func Sign(secret string, c Claims) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(c.Canonical()))
	return hex.EncodeToString(mac.Sum(nil))
}

func Verify(secret string, c Claims, sig string, now time.Time) error {
	if err := c.Validate(); err != nil {
		return err
	}
	expected := Sign(secret, c)
	if !hmac.Equal([]byte(expected), []byte(sig)) {
		return ErrInvalidSignature
	}
	delta := now.Unix() - c.IssuedAt
	if delta > 60 || delta < -60 {
		return ErrClaimsExpired
	}
	return nil
}
