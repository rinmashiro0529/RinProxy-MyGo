// Package ports defines the boundaries consumed by Core, not host implementations.
package ports

import (
	"errors"
	"net/http"
	"time"

	"cpa-quota-mygo/internal/core/domain"
)

type Timer interface {
	C() <-chan time.Time
	Stop() bool
}
type Clock interface {
	NowUTC() time.Time
	NewTimer(time.Duration) Timer
}
type SystemClock struct{}

func (SystemClock) NowUTC() time.Time              { return time.Now().UTC() }
func (SystemClock) NewTimer(d time.Duration) Timer { return systemTimer{time.NewTimer(d)} }

type systemTimer struct{ *time.Timer }

func (t systemTimer) C() <-chan time.Time { return t.Timer.C }

// HTTPDoer returns only bounded non-streaming responses; request context owns cancellation.
type HTTPDoer interface {
	Do(*http.Request, domain.Layer) (HTTPResponse, error)
}
type HTTPResponse struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

type Namespace string

const (
	Management Namespace = "management"
	Inference  Namespace = "inference"
	Search     Namespace = "search"
)

var (
	ErrNotFound               = errors.New("secret record not found")
	ErrDecryptFailed          = errors.New("secret record could not be decrypted")
	ErrStorageUnavailable     = errors.New("secure storage unavailable")
	ErrNativeInputUnavailable = errors.New("native_input_unavailable")
)

// A binding is a canonical server identifier or provider ID.
// Implementations accept protected records up to 16 KiB; never fall back to plaintext.
type SecretStore interface {
	Get(Namespace, string) ([]byte, error)
	Put(Namespace, string, []byte) error
	Delete(Namespace, string) error
}
