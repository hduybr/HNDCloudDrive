package drive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"hnd/clouddrive/journal"
)

// ErrConditionalUnverified intentionally fails closed. Google documents
// files.update but not a reliable atomic version-CAS contract for all upload
// types. A live isolated stale-ETag test is required before enabling writes.
var ErrConditionalUnverified = errors.New("conditional Drive writes are disabled pending isolated live validation")

type ConditionalWriter struct {
	client     *Client
	uploadBase string
	verified   bool
}

// NewConditionalWriter creates a disabled writer. No production code can
// silently opt into overwriting originals. The test harness verifies the wire
// contract; that is not evidence that Google's server honors the condition.
func NewConditionalWriter(client *Client) *ConditionalWriter {
	return &ConditionalWriter{client: client, uploadBase: "https://www.googleapis.com/upload/drive/v3"}
}

func (w *ConditionalWriter) Update(ctx context.Context, id, base, digest string, size int64, body io.Reader) (File, error) {
	if !w.verified {
		return File{}, ErrConditionalUnverified
	}
	if !validID(id) || base == "" || size < 0 || len(digest) != 64 {
		return File{}, errors.New("invalid conditional upload")
	}
	// This preview uses one bounded media request. Resumable upload and
	// its final-commit conflict semantics need separate validation.
	if size > 5<<20 {
		return File{}, errors.New("resumable update not yet enabled")
	}
	query := url.Values{"fields": {fields}, "supportsAllDrives": {"true"}}
	resp, e := w.client.request(ctx, "/files/"+id, query)
	if e != nil {
		return File{}, e
	}
	var before File
	e = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&before)
	etag := resp.Header.Get("ETag")
	resp.Body.Close()
	if e != nil || before.ID != id || before.Trashed {
		return File{}, errors.New("invalid preflight metadata")
	}
	if strings.EqualFold(before.SHA256, digest) && before.Size != nil && *before.Size == size {
		return before, nil
	}
	if before.Version != base {
		return File{}, journal.ErrConflict
	}
	if len(etag) < 2 || etag[0] != '"' || etag[len(etag)-1] != '"' || strings.ContainsAny(etag, "\r\n") {
		return File{}, ErrConditionalUnverified
	}
	query.Set("uploadType", "media")
	req, e := http.NewRequestWithContext(ctx, http.MethodPatch, w.uploadBase+"/files/"+id+"?"+query.Encode(), body)
	if e != nil {
		return File{}, errors.New("cannot construct upload")
	}
	req.ContentLength = size
	if size == 0 {
		req.Body = http.NoBody
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("If-Match", etag)
	response, e := w.client.http.Do(req)
	if e != nil {
		return File{}, errors.New("upload outcome uncertain; reconcile before retry")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusPreconditionFailed || response.StatusCode == http.StatusConflict {
		return File{}, journal.ErrConflict
	}
	if response.StatusCode != http.StatusOK {
		return File{}, fmt.Errorf("Drive upload failed (HTTP %d)", response.StatusCode)
	}
	var after File
	if e = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&after); e != nil || after.ID != id || after.Version == "" || after.Size == nil || *after.Size != size || !strings.EqualFold(after.SHA256, digest) {
		return File{}, errors.New("Drive upload acknowledgement not verified")
	}
	return after, nil
}
