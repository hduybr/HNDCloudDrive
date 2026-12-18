//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"net/http"
	"time"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

type isolatedOfflineTransport struct{}

func (isolatedOfflineTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("isolated offline acceptance: network intentionally unavailable")
}

// CheckOfflineMyDriveViewer reopens the actual saved CFAPI namespace while
// every HTTP request is rejected in process. It never calls Google and never
// alters cloud files, queues, credentials or enrollment. Run it only after the
// live viewing owner has exited gracefully.
func CheckOfflineMyDriveViewer(ctx context.Context, store *auth.WindowsStore) (TrayReport, error) {
	client := &http.Client{Timeout: 2 * time.Second, Transport: isolatedOfflineTransport{}}
	return RunMyDriveViewer(ctx, drive.New(client), store, true)
}
