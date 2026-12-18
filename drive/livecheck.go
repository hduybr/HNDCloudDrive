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
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
)

type LiveReport struct {
	Name                        string
	Read, Update, StaleRejected bool
}

func hashContent(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func exactContent(f File, id, body string) bool {
	return f.ID == id && !f.Trashed && f.Size != nil && *f.Size == int64(len(body)) && strings.EqualFold(f.SHA256, hashContent(body))
}
func strongTag(tag string) bool {
	return len(tag) > 2 && tag[0] == '"' && tag[len(tag)-1] == '"' && !strings.ContainsAny(tag[1:len(tag)-1], "\"\r\n")
}

// LiveConditionalCheck deliberately accepts no existing file ID and creates
// its own uniquely named synthetic file. It never activates the production
// writer. The disposable test file remains in Drive for manual inspection.
func (c *Client) LiveConditionalCheck(ctx context.Context) (LiveReport, error) {
	return c.liveCheck(ctx, "https://www.googleapis.com/upload/drive/v3")
}
func (c *Client) liveCheck(ctx context.Context, uploadBase string) (report LiveReport, err error) {
	var nonce [12]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return
	}
	name := "HNDCloudDrive-test-" + hex.EncodeToString(nonce[:]) + ".txt"
	resp, err := c.request(ctx, "/files/generateIds", url.Values{"count": {"1"}, "space": {"drive"}, "type": {"files"}})
	if err != nil {
		return
	}
	var result struct {
		IDs []string `json:"ids"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result)
	resp.Body.Close()
	if err != nil || len(result.IDs) != 1 || !validID(result.IDs[0]) {
		return report, errors.New("invalid generated test file identity")
	}
	id := result.IDs[0]
	original := "HND CloudDrive synthetic baseline\n"
	newer := "HND CloudDrive synthetic update\n"
	stale := "HND CloudDrive synthetic stale write\n"
	var payload bytes.Buffer
	multi := multipart.NewWriter(&payload)
	header := textproto.MIMEHeader{"Content-Type": {"application/json; charset=UTF-8"}}
	part, err := multi.CreatePart(header)
	if err != nil {
		return report, err
	}
	if err = json.NewEncoder(part).Encode(map[string]string{"id": id, "name": name, "mimeType": "text/plain"}); err != nil {
		return report, err
	}
	part, err = multi.CreatePart(textproto.MIMEHeader{"Content-Type": {"text/plain"}})
	if err != nil {
		return report, err
	}
	if _, err = io.WriteString(part, original); err != nil {
		return report, err
	}
	if err = multi.Close(); err != nil {
		return report, err
	}
	query := url.Values{"uploadType": {"multipart"}, "fields": {fields}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadBase+"/files?"+query.Encode(), bytes.NewReader(payload.Bytes()))
	if err != nil {
		return report, err
	}
	req.Header.Set("Content-Type", "multipart/related; boundary="+multi.Boundary())
	report.Name = name // outcome may be uncertain; retain the unique name
	resp, err = c.http.Do(req)
	if err != nil {
		return report, errors.New("test file creation outcome uncertain")
	}
	var created File
	status := resp.StatusCode
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&created)
	resp.Body.Close()
	if status != http.StatusOK || err != nil || created.Name != name || !exactContent(created, id, original) {
		return report, errors.New("test creation not confirmed; no further writes")
	}
	metadata := func() (File, string, error) {
		r, e := c.request(ctx, "/files/"+id, url.Values{"fields": {fields}})
		if e != nil {
			return File{}, "", e
		}
		defer r.Body.Close()
		var f File
		if e = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&f); e != nil || f.ID != id || f.Name != name || f.Trashed {
			return File{}, "", errors.New("test identity no longer matches")
		}
		return f, r.Header.Get("ETag"), nil
	}
	first, oldTag, err := metadata()
	if err != nil || !exactContent(first, id, original) {
		return report, errors.New("test read failed")
	}
	body, err := c.Download(ctx, first)
	if err != nil {
		return report, err
	}
	read, err := io.ReadAll(io.LimitReader(body, 1<<20))
	body.Close()
	if err != nil || string(read) != original {
		return report, errors.New("test download content mismatch")
	}
	report.Read = true
	if !strongTag(oldTag) {
		return report, ErrConditionalUnverified
	}
	patch := func(tag, content string) (int, error) {
		q := url.Values{"uploadType": {"media"}, "fields": {fields}}
		req, e := http.NewRequestWithContext(ctx, http.MethodPatch, uploadBase+"/files/"+id+"?"+q.Encode(), strings.NewReader(content))
		if e != nil {
			return 0, e
		}
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("If-Match", tag)
		r, e := c.http.Do(req)
		if e != nil {
			return 0, errors.New("test update outcome uncertain")
		}
		defer r.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
		return r.StatusCode, nil
	}
	status, err = patch(oldTag, newer)
	if err != nil || status != http.StatusOK {
		return report, fmt.Errorf("current-version synthetic update not confirmed (HTTP %d)", status)
	}
	updated, newTag, err := metadata()
	if err != nil || !exactContent(updated, id, newer) || updated.Version == first.Version {
		return report, errors.New("test update content not confirmed")
	}
	report.Update = true
	if !strongTag(newTag) || newTag == oldTag {
		return report, ErrConditionalUnverified
	}
	status, err = patch(oldTag, stale)
	if err != nil {
		return report, err
	}
	final, _, err := metadata()
	if err != nil {
		return report, err
	}
	if status != http.StatusPreconditionFailed || !exactContent(final, id, newer) {
		return report, fmt.Errorf("stale write protection not proven (HTTP %d); general writes remain disabled", status)
	}
	report.StaleRejected = true
	return report, nil
}
