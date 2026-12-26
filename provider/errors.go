package provider

import (
	"context"
	"errors"
	"fmt"
)

// Sentinel errors mapped onto gRPC statuses by main.go:
//   - ErrRateLimited    -> RESOURCE_EXHAUSTED (HTTP 429 or active cooldown pause)
//   - ErrKeyRejected    -> UNAUTHENTICATED (configured API key rejected)
//   - ErrUnavailable    -> UNAVAILABLE (network error or HTTP 5xx)
//   - ErrUnusableAnswer -> INTERNAL (oversized or malformed upstream payload)
var (
	ErrRateLimited    = errors.New("upstream rate limit reached")
	ErrKeyRejected    = errors.New("upstream rejected api key")
	ErrUnavailable    = errors.New("upstream service unavailable")
	ErrUnusableAnswer = errors.New("upstream returned unusable data")
)

// errDeadlineTooShort marks a rate limit that only this caller has no time to
// wait out. Callers sharing its lookup start over, as for any expired context.
var errDeadlineTooShort = fmt.Errorf("request deadline too short: %w", context.DeadlineExceeded)
