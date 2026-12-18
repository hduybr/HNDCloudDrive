package drive

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type TransferReport struct {
	Name                                          string
	Bytes                                         int
	ResumeOffset                                  int64
	UploadMillis, DownloadMillis                  int64
	Created, Downloaded, OfflineCache, ChangeFeed bool
	V3StrongETag, V2StrongETag                    bool
	V2FreshStatus, V2StaleStatus                  int
	V2FreshVerified, V2StaleRejected              bool
}

func statusError(operation string, status int) error {
	return &HTTPStatusError{Status: status, Detail: fmt.Sprintf("%s: HTTP %d", operation, status)}
}
func transferRequest(ctx context.Context, client *http.Client, method, endpoint string, body []byte, headers map[string]string) (*http.Response, error) {
	req, e := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if e != nil {
		return nil, errors.New("invalid transfer request")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	r, e := client.Do(req)
	if e != nil {
		return nil, errors.New("transfer request failed; remote result may be uncertain")
	}
	return r, nil
}
func resumeOffset(r *http.Response, total int64) (int64, error) {
	if r.StatusCode != 308 {
		return 0, statusError("resume incomplete", r.StatusCode)
	}
	h := r.Header.Get("Range")
	if h == "" {
		return 0, nil
	}
	if !strings.HasPrefix(h, "bytes=0-") {
		return 0, errors.New("invalid resumable range")
	}
	n, e := strconv.ParseInt(strings.TrimPrefix(h, "bytes=0-"), 10, 64)
	if e != nil || n < 0 || n >= total-1 {
		return 0, errors.New("invalid resumable offset")
	}
	return n + 1, nil
}

// Prevent redirects and accept resumable URLs only on the trusted Google
// upload endpoint. Never emit the session URI, token or response body.
func validSessionURL(raw, uploadBase string) bool {
	u, e := url.Parse(raw)
	if e != nil {
		return false
	}
	b, e := url.Parse(uploadBase)
	if e != nil {
		return false
	}
	return u.Scheme == b.Scheme && u.Host == b.Host && u.User == nil && u.Fragment == "" && u.Path == b.Path+"/files" && u.Query().Get("upload_id") != ""
}
func (c *Client) LiveTransferCheck(ctx context.Context, cache *Cache) (report TransferReport, err error) {
	const uploadBase = "https://www.googleapis.com/upload/drive/v3"
	// All mutations are restricted to a newly generated synthetic file ID.
	// A copy of the client prevents following redirects during session uploads.
	httpClient := *c.http
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c = &Client{http: &httpClient, base: c.base}
	var nonce [12]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return
	}
	report.Name = "HNDCloudDrive-transfer-" + hex.EncodeToString(nonce[:]) + ".bin"
	payload := make([]byte, 6*1024*1024+123)
	if _, err = rand.Read(payload); err != nil {
		return
	}
	report.Bytes = len(payload)
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	token, err := c.StartToken(ctx)
	if err != nil {
		return report, err
	}
	resp, err := c.request(ctx, "/files/generateIds", url.Values{"count": {"1"}, "space": {"drive"}, "type": {"files"}})
	if err != nil {
		return report, err
	}
	var ids struct {
		IDs []string `json:"ids"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&ids)
	resp.Body.Close()
	if err != nil || len(ids.IDs) != 1 || !validID(ids.IDs[0]) {
		return report, errors.New("invalid synthetic ID")
	}
	id := ids.IDs[0]
	meta, _ := json.Marshal(map[string]string{"id": id, "name": report.Name, "mimeType": "application/octet-stream"})
	query := url.Values{"uploadType": {"resumable"}, "fields": {fields}}
	start := time.Now()
	resp, err = transferRequest(ctx, c.http, http.MethodPost, uploadBase+"/files?"+query.Encode(), meta, map[string]string{"Content-Type": "application/json; charset=UTF-8", "X-Upload-Content-Type": "application/octet-stream", "X-Upload-Content-Length": strconv.Itoa(len(payload))})
	if err != nil {
		return report, err
	}
	session := resp.Header.Get("Location")
	status := resp.StatusCode
	resp.Body.Close()
	if status != 200 {
		return report, statusError("start resumable", status)
	}
	if !validSessionURL(session, uploadBase) {
		return report, errors.New("unexpected resumable URL")
	}
	const first = 1024 * 1024
	put := func(offset, end int64) (*http.Response, error) {
		return transferRequest(ctx, c.http, http.MethodPut, session, payload[offset:end], map[string]string{"Content-Type": "application/octet-stream", "Content-Range": fmt.Sprintf("bytes %d-%d/%d", offset, end-1, len(payload))})
	}
	resp, err = put(0, first)
	if err != nil {
		return report, err
	}
	offset, err := resumeOffset(resp, int64(len(payload)))
	resp.Body.Close()
	if err != nil || offset != first {
		return report, errors.New("first chunk not acknowledged")
	}
	// Deliberately stop sending data and query the acknowledged range, as
	// after reconnect. This exercises protocol resumption, not physical outage.
	resp, err = transferRequest(ctx, c.http, http.MethodPut, session, nil, map[string]string{"Content-Range": fmt.Sprintf("bytes */%d", len(payload))})
	if err != nil {
		return report, err
	}
	report.ResumeOffset, err = resumeOffset(resp, int64(len(payload)))
	resp.Body.Close()
	if err != nil || report.ResumeOffset != first {
		return report, errors.New("resume offset mismatch")
	}
	// Remaining chunk exceeds 5 MB but is a final chunk of resumable upload.
	resp, err = put(report.ResumeOffset, int64(len(payload)))
	if err != nil {
		return report, err
	}
	var f File
	status = resp.StatusCode
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&f)
	resp.Body.Close()
	if (status != 200 && status != 201) || err != nil || f.ID != id || f.Name != report.Name || f.Size == nil || *f.Size != int64(len(payload)) || !strings.EqualFold(f.SHA256, digest) {
		return report, errors.New("upload confirmation mismatch")
	}
	report.Created = true
	report.UploadMillis = time.Since(start).Milliseconds()
	resp, err = c.request(ctx, "/files/"+id, url.Values{"fields": {fields}})
	if err != nil {
		return report, err
	}
	report.V3StrongETag = strongTag(resp.Header.Get("ETag"))
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&f)
	resp.Body.Close()
	if err != nil || f.ID != id || f.Name != report.Name || f.SHA256 != digest {
		return report, errors.New("test metadata mismatch")
	}
	start = time.Now()
	cached, err := cache.Open(ctx, f, c)
	if err != nil {
		return report, err
	}
	h := sha256.New()
	n, err := io.Copy(h, cached)
	cached.Close()
	if err != nil || n != int64(len(payload)) || hex.EncodeToString(h.Sum(nil)) != digest {
		return report, errors.New("download digest mismatch")
	}
	report.Downloaded = true
	report.DownloadMillis = time.Since(start).Milliseconds()
	// Offline check passes nil source, so no network access is possible.
	cached, err = cache.Open(ctx, f, nil)
	if err != nil {
		return report, err
	}
	h.Reset()
	n, err = io.Copy(h, cached)
	cached.Close()
	if err != nil || n != int64(len(payload)) || hex.EncodeToString(h.Sum(nil)) != digest {
		return report, errors.New("offline digest mismatch")
	}
	report.OfflineCache = true
	// Only inspect the ID of the synthetic file, never list personal metadata.
	for i := 0; i < 16; i++ {
		page, e := c.Changes(ctx, token)
		if e != nil {
			return report, e
		}
		for _, change := range page.Changes {
			if change.FileID == id && !change.Removed {
				report.ChangeFeed = true
				break
			}
		}
		if report.ChangeFeed || page.Next == "" {
			break
		}
		token = page.Next
	}
	// Independently test v2's documented ETag field. v2 is not adopted in
	// production until the actual stale-write semantics are demonstrated.
	readV2 := func() (string, error) {
		q := url.Values{"fields": {"id,title,etag,version"}}
		r, e := transferRequest(ctx, c.http, http.MethodGet, "https://www.googleapis.com/drive/v2/files/"+id+"?"+q.Encode(), nil, nil)
		if e != nil {
			return "", e
		}
		defer r.Body.Close()
		if r.StatusCode != 200 {
			return "", statusError("v2 metadata", r.StatusCode)
		}
		var v struct{ ID, Title, ETag, Version string }
		if e = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&v); e != nil || v.ID != id || v.Title != report.Name {
			return "", errors.New("v2 test identity mismatch")
		}
		return v.ETag, nil
	}
	old, err := readV2()
	if err != nil {
		return report, err
	}
	report.V2StrongETag = strongTag(old)
	if !report.V2StrongETag {
		return report, ErrConditionalUnverified
	}
	patch := func(tag, body string) (int, error) {
		q := url.Values{"uploadType": {"media"}, "newRevision": {"true"}, "fields": {"id,etag,version"}}
		r, e := transferRequest(ctx, c.http, http.MethodPut, "https://www.googleapis.com/upload/drive/v2/files/"+id+"?"+q.Encode(), []byte(body), map[string]string{"Content-Type": "application/octet-stream", "If-Match": tag})
		if e != nil {
			return 0, e
		}
		defer r.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
		return r.StatusCode, nil
	}
	fresh := "HND CloudDrive synthetic v2 update"
	report.V2FreshStatus, err = patch(old, fresh)
	if err != nil {
		return report, err
	}
	if report.V2FreshStatus != 200 {
		return report, statusError("v2 current-version test", report.V2FreshStatus)
	}
	after, err := c.Metadata(ctx, id)
	if err != nil {
		return report, err
	}
	if !exactContent(after, id, fresh) || after.Version == f.Version {
		return report, errors.New("v2 fresh update not confirmed")
	}
	report.V2FreshVerified = true
	tag, err := readV2()
	if err != nil {
		return report, err
	}
	if !strongTag(tag) || tag == old {
		return report, ErrConditionalUnverified
	}
	report.V2StaleStatus, err = patch(old, "HND CloudDrive synthetic stale v2 write")
	if err != nil {
		return report, err
	}
	after, err = c.Metadata(ctx, id)
	if err != nil {
		return report, err
	}
	report.V2StaleRejected = report.V2StaleStatus == 412 && exactContent(after, id, fresh)
	if !report.V2StaleRejected {
		return report, ErrConditionalUnverified
	}
	return report, nil
}
