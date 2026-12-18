// Package drive contains the Google Drive API boundary. The initial probe is
// read-only and retrieves no file content or listing.
package drive

import (
	"context"
	"errors"
	"io"
	"net/http"
)

// Probe verifies authorized access without mutating Drive or logging private data.
func Probe(ctx context.Context, client *http.Client) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.googleapis.com/drive/v3/about?fields=storageQuota", nil)
	if err != nil {
		return errors.New("cannot create Drive request")
	}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("Google Drive request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("Google Drive rejected the read-only probe")
	}
	_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return errors.New("cannot read Drive response")
	}
	return nil
}
