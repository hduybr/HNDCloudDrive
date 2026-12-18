package drive

import (
	"errors"
	"net/http"
)

// HTTPStatusError preserves a verified Google HTTP status across call layers.
// In particular, transient provider outages must not be confused with OAuth
// denial, a missing object or an unsafe conflicting mutation.
type HTTPStatusError struct {
	Status int
	Detail string
}

func (e *HTTPStatusError) Error() string {
	if e == nil {
		return "unknown Google HTTP error"
	}
	return e.Detail
}

// TemporaryProviderFailure only classifies explicit retryable Google server
// statuses. It is never authorization to perform, commit or replay a cloud
// mutation; callers may locally journal unsynced data without network I/O.
func TemporaryProviderFailure(err error) bool {
	var status *HTTPStatusError
	if !errors.As(err, &status) {
		return false
	}
	switch status.Status {
	case http.StatusRequestTimeout,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}
