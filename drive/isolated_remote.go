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
	"strconv"
	"strings"

	"hnd/clouddrive/journal"
)

// IsolatedRemote runs the actual sync engine against one newly created test
// file. No constructor accepts an existing ID. The default SyncRemote writer
// stays disabled until the production namespace and all write policies pass.
type IsolatedRemote struct {
	*Client
	id, name    string
	v2, upload2 string
}

func CreateIsolatedRemote(ctx context.Context, c *Client) (*IsolatedRemote, File, error) {
	hc := *c.http
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c = &Client{http: &hc, base: c.base}
	var nonce [12]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return nil, File{}, e
	}
	name := "HNDCloudDrive-sync-" + hex.EncodeToString(nonce[:]) + ".txt"
	resp, e := c.request(ctx, "/files/generateIds", url.Values{"count": {"1"}, "space": {"drive"}, "type": {"files"}})
	if e != nil {
		return nil, File{}, e
	}
	var ids struct {
		IDs []string `json:"ids"`
	}
	e = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&ids)
	resp.Body.Close()
	if e != nil || len(ids.IDs) != 1 || !validID(ids.IDs[0]) {
		return nil, File{}, errors.New("invalid isolated ID")
	}
	id := ids.IDs[0]
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	part, e := m.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/json; charset=UTF-8"}})
	if e != nil {
		return nil, File{}, e
	}
	if e = json.NewEncoder(part).Encode(map[string]string{"id": id, "name": name, "mimeType": "application/octet-stream"}); e != nil {
		return nil, File{}, e
	}
	part, e = m.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/octet-stream"}})
	if e != nil {
		return nil, File{}, e
	}
	if _, e = io.WriteString(part, IsolatedBaseline); e != nil {
		return nil, File{}, e
	}
	if e = m.Close(); e != nil {
		return nil, File{}, e
	}
	q := url.Values{"uploadType": {"multipart"}, "fields": {fields}}
	resp, e = transferRequest(ctx, c.http, http.MethodPost, "https://www.googleapis.com/upload/drive/v3/files?"+q.Encode(), b.Bytes(), map[string]string{"Content-Type": "multipart/related; boundary=" + m.Boundary()})
	if e != nil {
		return nil, File{}, e
	}
	defer resp.Body.Close()
	var f File
	if (resp.StatusCode != 200 && resp.StatusCode != 201) || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&f) != nil || f.Name != name || !exactContent(f, id, IsolatedBaseline) {
		return nil, File{}, errors.New("isolated file creation not confirmed")
	}
	return &IsolatedRemote{Client: c, id: id, name: name, v2: "https://www.googleapis.com/drive/v2", upload2: "https://www.googleapis.com/upload/drive/v2"}, f, nil
}

const IsolatedBaseline = "HND isolated sync baseline\n"

func (r *IsolatedRemote) Metadata(ctx context.Context, id string) (File, error) {
	if id != r.id {
		return File{}, errors.New("outside isolated fixture")
	}
	f, e := r.Client.Metadata(ctx, id)
	if e != nil {
		return f, e
	}
	if f.Name != r.name || f.Trashed {
		return File{}, errors.New("isolated fixture changed identity")
	}
	return f, nil
}
func (r *IsolatedRemote) Download(ctx context.Context, f File) (io.ReadCloser, error) {
	if f.ID != r.id || f.Name != r.name {
		return nil, errors.New("outside isolated fixture")
	}
	return r.Client.Download(ctx, f)
}
func (r *IsolatedRemote) Changes(ctx context.Context, cursor string) (ChangePage, error) {
	p, e := r.Client.Changes(ctx, cursor)
	if e != nil {
		return p, e
	}
	filtered := p.Changes[:0]
	for _, v := range p.Changes {
		if v.FileID == r.id {
			filtered = append(filtered, v)
		}
	}
	p.Changes = filtered
	return p, nil
}

type v2Meta struct{ ID, Title, ETag, Version string }

func (r *IsolatedRemote) v2Metadata(ctx context.Context) (v2Meta, error) {
	var v v2Meta
	q := url.Values{"fields": {"id,title,etag,version"}}
	res, e := transferRequest(ctx, r.http, http.MethodGet, r.v2+"/files/"+r.id+"?"+q.Encode(), nil, nil)
	if e != nil {
		return v, e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return v, statusError("v2 metadata", res.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&v) != nil || v.ID != r.id || v.Title != r.name || v.Version == "" || !strongTag(v.ETag) {
		return v, ErrConditionalUnverified
	}
	return v, nil
}
func (r *IsolatedRemote) Update(ctx context.Context, id, base, digest string, size int64, body io.Reader) (File, error) {
	if id != r.id || base == "" || size < 0 || size > 5_000_000 {
		return File{}, errors.New("outside isolated small-file write policy")
	}
	raw, e := hex.DecodeString(digest)
	if e != nil || len(raw) != 32 {
		return File{}, errors.New("invalid snapshot hash")
	}
	data, e := io.ReadAll(io.LimitReader(body, size+1))
	if e != nil || int64(len(data)) != size {
		return File{}, errors.New("invalid snapshot length")
	}
	h := sha256.Sum256(data)
	if !strings.EqualFold(hex.EncodeToString(h[:]), digest) {
		return File{}, errors.New("invalid snapshot checksum")
	}
	before, e := r.Metadata(ctx, id)
	if e != nil {
		return File{}, e
	}
	if before.Size != nil && *before.Size == size && strings.EqualFold(before.SHA256, digest) {
		return before, nil
	}
	if before.Version != base {
		return File{}, journal.ErrConflict
	}
	old, e := r.v2Metadata(ctx)
	if e != nil {
		return File{}, e
	}
	if old.Version != base {
		return File{}, journal.ErrConflict
	}
	q := url.Values{"uploadType": {"media"}, "newRevision": {"true"}, "fields": {"id,version,etag"}}
	res, e := transferRequest(ctx, r.http, http.MethodPut, r.upload2+"/files/"+id+"?"+q.Encode(), data, map[string]string{"Content-Type": "application/octet-stream", "If-Match": old.ETag})
	if e != nil {
		return File{}, e
	}
	defer res.Body.Close()
	if res.StatusCode == 412 || res.StatusCode == 409 {
		return File{}, journal.ErrConflict
	}
	if res.StatusCode != 200 {
		return File{}, statusError("conditional update", res.StatusCode)
	}
	var ack v2Meta
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&ack) != nil || ack.ID != id || ack.Version == "" || ack.Version == base {
		return File{}, errors.New("unverified v2 acknowledgement")
	}
	after, e := r.Metadata(ctx, id)
	if e != nil {
		return File{}, e
	}
	if after.Version == "" || after.Size == nil || *after.Size != size || !strings.EqualFold(after.SHA256, digest) {
		return File{}, errors.New("post-update verification failed; snapshot retained")
	}
	return after, nil
}

// WriteFixture simulates a separate writer on this synthetic file only.
// Metadata-only version drift may be retried, but never changed content.
func (r *IsolatedRemote) WriteFixture(ctx context.Context, expectedHash, content string) (File, error) {
	desired := hashContent(content)
	for attempt := 0; attempt < 4; attempt++ {
		current, err := r.Metadata(ctx, r.id)
		if err != nil {
			return File{}, err
		}
		if current.SHA256 == desired && current.Size != nil && *current.Size == int64(len(content)) {
			return current, nil
		}
		if current.SHA256 != expectedHash {
			return File{}, journal.ErrConflict
		}
		result, err := r.Update(ctx, r.id, current.Version, desired, int64(len(content)), strings.NewReader(content))
		if !errors.Is(err, journal.ErrConflict) {
			return result, err
		}
	}
	return File{}, journal.ErrConflict
}

type LargeCheck struct {
	Bytes                                                                         int
	FreshStatus, StaleStartStatus, StaleFinalStatus                               int
	FreshVerified, ResumeVerified, StaleStartRejected, MidUploadConflictProtected bool
}

func (r *IsolatedRemote) CheckLarge(ctx context.Context) (out LargeCheck, err error) {
	payload := make([]byte, 6*1024*1024+123)
	if _, err = rand.Read(payload); err != nil {
		return
	}
	out.Bytes = len(payload)
	sum := sha256.Sum256(payload)
	expected := hex.EncodeToString(sum[:])
	current, err := r.v2Metadata(ctx)
	if err != nil {
		return out, err
	}
	begin := func(tag string) (string, int, error) {
		q := url.Values{"uploadType": {"resumable"}, "newRevision": {"true"}, "fields": {"id,version,etag"}}
		res, e := transferRequest(ctx, r.http, http.MethodPut, r.upload2+"/files/"+r.id+"?"+q.Encode(), []byte("{}"), map[string]string{"Content-Type": "application/json; charset=UTF-8", "X-Upload-Content-Type": "application/octet-stream", "X-Upload-Content-Length": strconv.Itoa(len(payload)), "If-Match": tag})
		if e != nil {
			return "", 0, e
		}
		defer res.Body.Close()
		code := res.StatusCode
		if code != 200 {
			return "", code, nil
		}
		session := res.Header.Get("Location")
		u, e := url.Parse(session)
		b, _ := url.Parse(r.upload2)
		if e != nil || u.Scheme != b.Scheme || u.Host != b.Host || u.User != nil || u.Fragment != "" || u.Path != b.Path+"/files/"+r.id || u.Query().Get("upload_id") == "" {
			return "", code, errors.New("unexpected isolated resumable session URL")
		}
		return session, code, nil
	}
	chunk := func(session string, off, end int) (*http.Response, error) {
		return transferRequest(ctx, r.http, http.MethodPut, session, payload[off:end], map[string]string{"Content-Type": "application/octet-stream", "Content-Range": fmt.Sprintf("bytes %d-%d/%d", off, end-1, len(payload))})
	}
	first := 1024 * 1024
	partial := func(session string) error {
		res, e := chunk(session, 0, first)
		if e != nil {
			return e
		}
		offset, e := resumeOffset(res, int64(len(payload)))
		res.Body.Close()
		if e != nil || offset != int64(first) {
			return errors.New("large update chunk not acknowledged")
		}
		res, e = transferRequest(ctx, r.http, http.MethodPut, session, nil, map[string]string{"Content-Range": fmt.Sprintf("bytes */%d", len(payload))})
		if e != nil {
			return e
		}
		offset, e = resumeOffset(res, int64(len(payload)))
		res.Body.Close()
		if e != nil || offset != int64(first) {
			return errors.New("large update resume not confirmed")
		}
		return nil
	}
	session, code, err := begin(current.ETag)
	if err != nil {
		return out, err
	}
	if code != 200 {
		return out, statusError("start large update", code)
	}
	if err = partial(session); err != nil {
		return out, err
	}
	out.ResumeVerified = true
	res, err := chunk(session, first, len(payload))
	if err != nil {
		return out, err
	}
	out.FreshStatus = res.StatusCode
	res.Body.Close()
	if out.FreshStatus != 200 {
		return out, statusError("finish large update", out.FreshStatus)
	}
	latest, err := r.Metadata(ctx, r.id)
	if err != nil {
		return out, err
	}
	if latest.Size == nil || *latest.Size != int64(len(payload)) || latest.SHA256 != expected {
		return out, errors.New("large update not verified")
	}
	out.FreshVerified = true
	// Check an already stale ETag at session creation.
	_, out.StaleStartStatus, err = begin(current.ETag)
	if err != nil {
		return out, err
	}
	out.StaleStartRejected = out.StaleStartStatus == 412
	now, err := r.v2Metadata(ctx)
	if err != nil {
		return out, err
	}
	if now.ETag == current.ETag {
		return out, ErrConditionalUnverified
	}
	// Create a valid session, send part, then simulate another writer using
	// an independent request. Observe whether Google rejects the stale finish.
	session, code, err = begin(now.ETag)
	if err != nil {
		return out, err
	}
	if code != 200 {
		return out, statusError("start concurrent large update", code)
	}
	if err = partial(session); err != nil {
		return out, err
	}
	other := "HND concurrent writer wins\n"
	if _, err = r.WriteFixture(ctx, expected, other); err != nil {
		return out, err
	}
	res, err = chunk(session, first, len(payload))
	if err != nil {
		return out, err
	}
	out.StaleFinalStatus = res.StatusCode
	res.Body.Close()
	final, err := r.Metadata(ctx, r.id)
	if err != nil {
		return out, err
	}
	out.MidUploadConflictProtected = out.StaleFinalStatus == 412 && exactContent(final, r.id, other)
	// A false flag is a finding, not permission to use resumable overwrites.
	return out, nil
}
