// Package gdrive adapts the private versioned workspace to the official
// Drive v3 create/read APIs. There is intentionally no overwrite or delete.
package gdrive

import (
	"bytes"
	"context"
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
	"regexp"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"hnd/clouddrive/workspace"
)

const (
	api                = "https://www.googleapis.com/drive/v3"
	upload             = "https://www.googleapis.com/upload/drive/v3/files"
	folderType         = "application/vnd.google-apps.folder"
	binaryType         = "application/octet-stream"
	objectFields       = "id,name,mimeType,parents,trashed,size,sha256Checksum,appProperties,capabilities(canDownload)"
	maxBinary    int64 = 5 << 20
	maxJSON      int64 = 2 << 20
)

var (
	partID        = regexp.MustCompile("^[A-Za-z0-9_-]{1,100}$")
	cloudID       = regexp.MustCompile("^[A-Za-z0-9_-]{1,512}$")
	sha           = regexp.MustCompile("^[0-9a-f]{64}$")
	ErrEnrollment = errors.New("wrong account or unverified workspace enrollment")
	ErrObject     = errors.New("version object is outside the enrolled workspace or failed verification")
)

type httpStatus int

func (e httpStatus) Error() string { return fmt.Sprintf("Drive workspace HTTP %d", int(e)) }

type Binding struct {
	Scope        workspace.Scope
	PermissionID string
	FolderID     string
}
type Adapter struct {
	src         oauth2.TokenSource
	rt          http.RoundTripper
	binding     Binding
	anchor      *Binding
	indexedName string
	mu          sync.Mutex
	known       map[string]workspace.Revision
	listed      map[string]bool
	pending     map[string]bool
}

func validBinding(b Binding) bool {
	return partID.MatchString(b.Scope.Workspace) && partID.MatchString(b.Scope.Document) && cloudID.MatchString(b.FolderID) && cloudID.MatchString(b.PermissionID)
}

// Open only accepts an app-owned enrollment, verified online against the same
// account that was recorded at enrollment. Caller must load authenticated local
// enrollment, never synthesize one from a pasted folder ID.
func Open(ctx context.Context, src oauth2.TokenSource, b Binding) (*Adapter, error) {
	return open(ctx, src, b, http.DefaultTransport)
}
func open(ctx context.Context, src oauth2.TokenSource, b Binding, rt http.RoundTripper) (*Adapter, error) {
	if src == nil || rt == nil || !validBinding(b) {
		return nil, ErrEnrollment
	}
	a := &Adapter{src: src, rt: rt, binding: b, known: map[string]workspace.Revision{}}
	if _, e := a.verified(ctx); e != nil {
		return nil, e
	}
	return a, nil
}

// For one operation capture an immutable access-token value, then use it for
// the account check and all subsequent requests. Never persist or log it.
func (a *Adapter) lease(ctx context.Context) (*http.Client, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	t, e := a.src.Token()
	if e != nil || t == nil || !t.Valid() {
		return nil, ErrEnrollment
	}
	v := oauth2.Token{AccessToken: t.AccessToken, TokenType: t.TokenType, Expiry: t.Expiry}
	h := &http.Client{Transport: &oauth2.Transport{Source: oauth2.StaticTokenSource(&v), Base: a.rt}, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var who struct{ User struct{ PermissionID string } }
	e = getJSON(ctx, h, api+"/about", url.Values{"fields": {"user(permissionId)"}}, &who)
	if e != nil {
		return nil, e
	}
	if who.User.PermissionID != a.binding.PermissionID {
		return nil, ErrEnrollment
	}
	return h, nil
}
func (a *Adapter) verified(ctx context.Context) (*http.Client, error) {
	h, e := a.lease(ctx)
	if e != nil {
		return nil, e
	}
	if a.anchor != nil {
		if e = verifyProductAnchor(ctx, h, *a.anchor); e != nil {
			return nil, e
		}
	}
	var m metadata
	e = getJSON(ctx, h, api+"/files/"+a.binding.FolderID, url.Values{"fields": {objectFields}}, &m)
	if e != nil {
		return nil, e
	}
	if a.anchor != nil {
		want := props(a.binding.Scope, "document", "", "", "")
		if a.indexedName != "" {
			want = indexedProps(a.binding.Scope, a.indexedName)
		}
		if !validProductChildMetadata(m, *a.anchor, a.binding, want) {
			return nil, ErrEnrollment
		}
		return h, nil
	}
	if m.ID != a.binding.FolderID || m.Trashed || m.MimeType != folderType || m.Name != rootName(a.binding.Scope) || !matchProps(m.AppProperties, props(a.binding.Scope, "root", "", "", "")) {
		return nil, ErrEnrollment
	}
	return h, nil
}

// verifiedMutation refuses newly observed duplicate indexed children before
// reserving or appending, even if the exact child was open earlier.
func (a *Adapter) verifiedMutation(ctx context.Context) (*http.Client, error) {
	h, e := a.verified(ctx)
	if e != nil {
		return nil, e
	}
	if a.indexedName != "" {
		if a.anchor == nil {
			return nil, ErrProductIndex
		}
		d := IndexedDocument{Name: a.indexedName, Folder: DocumentFolder{Anchor: *a.anchor, Document: a.binding}}
		if e = verifyIndexedListed(ctx, h, d); e != nil {
			return nil, e
		}
	}
	return h, nil
}

type metadata struct {
	ID, Name, MimeType string
	Parents            []string
	Trashed            bool
	Size               *int64 `json:"size,string"`
	SHA256Checksum     string
	AppProperties      map[string]string
	Capabilities       struct{ CanDownload bool }
}

func props(s workspace.Scope, kind, rev, parent, hash string) map[string]string {
	m := map[string]string{"hndSchema": "1", "hndKind": kind, "hndWorkspace": s.Workspace, "hndDocument": s.Document}
	if rev != "" {
		m["hndRevision"] = rev
	}
	if parent != "" {
		m["hndParent"] = parent
	}
	if hash != "" {
		m["hndSHA256"] = hash
	}
	return m
}
func matchProps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range b {
		if a[k] != v {
			return false
		}
	}
	return true
}
func rootName(s workspace.Scope) string { return "HND CloudDrive " + s.Workspace }
func revisionName(id string) string     { return "HND-Version-" + id + ".bin" }
func (a *Adapter) validRevision(r workspace.Revision) bool {
	return r.Scope == a.binding.Scope && partID.MatchString(r.ID) && cloudID.MatchString(r.ObjectID) &&
		r.ObjectID != a.binding.FolderID && r.Parent != r.ID && (r.Parent == "" || partID.MatchString(r.Parent)) &&
		r.Content.Size >= 0 && r.Content.Size <= maxBinary && sha.MatchString(r.Content.SHA256)
}
func (a *Adapter) parse(m metadata) (workspace.Revision, error) {
	if m.Trashed || m.MimeType != binaryType || m.Size == nil || !m.Capabilities.CanDownload || len(m.Parents) != 1 || m.Parents[0] != a.binding.FolderID {
		return workspace.Revision{}, ErrObject
	}
	pr := m.AppProperties
	r := workspace.Revision{Scope: a.binding.Scope, ID: pr["hndRevision"], ObjectID: m.ID, Parent: pr["hndParent"], Content: workspace.Content{SHA256: pr["hndSHA256"], Size: *m.Size}}
	if !a.validRevision(r) || m.Name != revisionName(r.ID) ||
		!matchProps(pr, props(r.Scope, "revision", r.ID, r.Parent, r.Content.SHA256)) ||
		(m.SHA256Checksum != "" && m.SHA256Checksum != r.Content.SHA256) {
		return workspace.Revision{}, ErrObject
	}
	return r, nil
}
func (a *Adapter) Reserve(ctx context.Context, s workspace.Scope) (string, error) {
	if s != a.binding.Scope {
		return "", ErrEnrollment
	}
	h, e := a.verifiedMutation(ctx)
	if e != nil {
		return "", e
	}
	id, e := generate(ctx, h)
	if id == a.binding.FolderID {
		return "", ErrObject
	}
	return id, e
}

// BindPendingRevision is called only for an immutable intent persisted before
// a create. Later calls must carry the same complete identity, including hash.
func (a *Adapter) BindPendingRevision(r workspace.Revision) error {
	if !a.validRevision(r) {
		return ErrObject
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if old, ok := a.known[r.ObjectID]; ok && old != r {
		return ErrObject
	}
	if len(a.known) >= workspace.MaxRevisions {
		if _, ok := a.known[r.ObjectID]; !ok {
			return workspace.ErrIncomplete
		}
	}
	a.known[r.ObjectID] = r
	if a.pending == nil {
		a.pending = map[string]bool{}
	}
	a.pending[r.ObjectID] = true
	return nil
}
func (a *Adapter) pinned(s workspace.Scope, id string) (workspace.Revision, error) {
	if s != a.binding.Scope || !cloudID.MatchString(id) {
		return workspace.Revision{}, ErrEnrollment
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	r, ok := a.known[id]
	if !ok {
		return workspace.Revision{}, ErrObject
	}
	return r, nil
}
func (a *Adapter) Read(ctx context.Context, s workspace.Scope, id string) (workspace.Revision, io.ReadCloser, error) {
	var blank workspace.Revision
	want, e := a.pinned(s, id)
	if e != nil {
		return blank, nil, e
	}
	h, e := a.verified(ctx)
	if e != nil {
		return blank, nil, e
	}
	var m metadata
	e = getJSON(ctx, h, api+"/files/"+id, url.Values{"fields": {objectFields}}, &m)
	if e == httpStatus(http.StatusNotFound) {
		return blank, nil, workspace.ErrObjectMissing
	}
	if e != nil {
		return blank, nil, e
	}
	actual, e := a.parse(m)
	if e != nil || actual != want {
		return blank, nil, ErrObject
	}
	media, e := request(ctx, h, http.MethodGet, api+"/files/"+id, url.Values{"alt": {"media"}}, "", nil, want.Content.Size)
	if e != nil {
		return blank, nil, e
	}
	if !matches(media, want.Content) {
		return blank, nil, ErrObject
	}
	return actual, io.NopCloser(bytes.NewReader(media)), nil
}
func (a *Adapter) Create(ctx context.Context, r workspace.Revision, src io.Reader) error {
	want, e := a.pinned(r.Scope, r.ObjectID)
	if e != nil {
		return e
	}
	a.mu.Lock()
	pending := a.pending[r.ObjectID]
	a.mu.Unlock()
	if !pending || want != r || src == nil {
		return ErrObject
	}
	payload, e := io.ReadAll(io.LimitReader(src, r.Content.Size+1))
	if e != nil {
		return e
	}
	if !matches(payload, r.Content) {
		return ErrObject
	}
	h, e := a.verifiedMutation(ctx)
	if e != nil {
		return e
	}
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	part, e := m.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/json; charset=UTF-8"}})
	if e != nil {
		return e
	}
	if e = json.NewEncoder(part).Encode(map[string]any{"id": r.ObjectID, "name": revisionName(r.ID), "mimeType": binaryType, "parents": []string{a.binding.FolderID}, "appProperties": props(r.Scope, "revision", r.ID, r.Parent, r.Content.SHA256)}); e != nil {
		return e
	}
	part, e = m.CreatePart(textproto.MIMEHeader{"Content-Type": {binaryType}})
	if e != nil {
		return e
	}
	if _, e = part.Write(payload); e != nil {
		return e
	}
	if e = m.Close(); e != nil {
		return e
	}
	raw, e := request(ctx, h, http.MethodPost, upload, url.Values{"uploadType": {"multipart"}, "fields": {"id"}}, "multipart/related; boundary="+m.Boundary(), b.Bytes(), maxJSON)
	if e == httpStatus(http.StatusConflict) {
		// 409 says nothing about exact membership or bytes. A caller (Publisher)
		// must now perform complete readback before acknowledging its journal.
		return nil
	}
	if e != nil {
		return e
	}
	var got struct{ ID string }
	if json.Unmarshal(raw, &got) != nil || got.ID != r.ObjectID {
		return ErrObject
	}
	return nil
}

// RestoreCatalog restores authenticated, previously accepted catalog records.
// It is valid only on a fresh adapter, before reading or restoring pending work.
func (a *Adapter) RestoreCatalog(records []workspace.Revision) error {
	if len(records) > workspace.MaxRevisions {
		return workspace.ErrIncomplete
	}
	if _, err := workspace.NewCatalog(a.binding.Scope, true, records); err != nil {
		return err
	}
	known := make(map[string]workspace.Revision, len(records))
	listed := make(map[string]bool, len(records))
	for _, r := range records {
		if !a.validRevision(r) || listed[r.ObjectID] {
			return ErrObject
		}
		listed[r.ObjectID] = true
		known[r.ObjectID] = r
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.listed != nil || len(a.known) != 0 || len(a.pending) != 0 {
		return ErrObject
	}
	a.known, a.listed = known, listed
	return nil
}

func (a *Adapter) Catalog(ctx context.Context) (workspace.Catalog, error) {
	return a.catalog(ctx, nil)
}

// CatalogWithCheckpoint accepts a graph only after the complete scoped list
// has been durably saved by the caller. save runs under the adapter lock and
// must not reenter it. Pair with RestoreCatalog when reopening the trial.
func (a *Adapter) CatalogWithCheckpoint(ctx context.Context, save func([]workspace.Revision) error) (workspace.Catalog, error) {
	if save == nil {
		return workspace.Catalog{}, workspace.ErrIncomplete
	}
	return a.catalog(ctx, save)
}

func (a *Adapter) catalog(ctx context.Context, save func([]workspace.Revision) error) (workspace.Catalog, error) {
	var blank workspace.Catalog
	h, e := a.verified(ctx)
	if e != nil {
		return blank, e
	}
	records := []workspace.Revision{}
	seen := map[string]bool{}
	next := ""
	for i := 0; i < 100; i++ {
		q := url.Values{"q": {"'" + a.binding.FolderID + "' in parents and trashed = false"}, "spaces": {"drive"}, "corpora": {"user"}, "pageSize": {"100"}, "fields": {"nextPageToken,incompleteSearch,files(" + objectFields + ")"}}
		if next != "" {
			q.Set("pageToken", next)
		}
		var page struct {
			Files            []metadata
			NextPageToken    string
			IncompleteSearch bool
		}
		if e = getJSON(ctx, h, api+"/files", q, &page); e != nil {
			return blank, e
		}
		if page.IncompleteSearch || len(page.Files)+len(records) > workspace.MaxRevisions {
			return blank, workspace.ErrIncomplete
		}
		for _, m := range page.Files {
			r, e := a.parse(m)
			if e != nil {
				return blank, e
			}
			records = append(records, r)
		}
		next = page.NextPageToken
		if next != "" {
			if len(next) > 8192 || seen[next] {
				return blank, workspace.ErrIncomplete
			}
			seen[next] = true
			continue
		}
		g, e := workspace.NewCatalog(a.binding.Scope, true, records)
		if e != nil {
			return blank, e
		}
		// Install all new pins atomically only after paging and graph validation.
		a.mu.Lock()
		additions := map[string]workspace.Revision{}
		listed := map[string]bool{}
		for _, r := range records {
			if listed[r.ObjectID] {
				a.mu.Unlock()
				return blank, workspace.ErrIncomplete
			}
			listed[r.ObjectID] = true
			if old, ok := a.known[r.ObjectID]; ok {
				if old != r {
					a.mu.Unlock()
					return blank, ErrObject
				}
			} else {
				additions[r.ObjectID] = r
			}
		}
		if len(a.known)+len(additions) > workspace.MaxRevisions {
			a.mu.Unlock()
			return blank, workspace.ErrIncomplete
		}
		// A previously seen revision disappearing is not permission to
		// roll back. It might be transient, moved, or removed externally.
		for id := range a.listed {
			if !listed[id] {
				a.mu.Unlock()
				return blank, workspace.ErrIncomplete
			}
		}

		if save != nil {
			if err := save(append([]workspace.Revision(nil), records...)); err != nil {
				a.mu.Unlock()
				return blank, err
			}
		}
		a.listed = listed
		for id, r := range additions {
			a.known[id] = r
		}
		a.mu.Unlock()
		return g, nil
	}
	return blank, workspace.ErrIncomplete
}

func matches(b []byte, c workspace.Content) bool {
	h := sha256.Sum256(b)
	return int64(len(b)) == c.Size && hex.EncodeToString(h[:]) == c.SHA256
}
func generate(ctx context.Context, h *http.Client) (string, error) {
	var r struct{ IDs []string }
	e := getJSON(ctx, h, api+"/files/generateIds", url.Values{"count": {"1"}, "space": {"drive"}, "type": {"files"}}, &r)
	if e != nil {
		return "", e
	}
	if len(r.IDs) != 1 || !cloudID.MatchString(r.IDs[0]) {
		return "", ErrObject
	}
	return r.IDs[0], nil
}
func getJSON(ctx context.Context, h *http.Client, u string, q url.Values, d any) error {
	p, e := request(ctx, h, http.MethodGet, u, q, "", nil, maxJSON)
	if e != nil {
		return e
	}
	if json.Unmarshal(p, d) != nil {
		return ErrObject
	}
	return nil
}
func request(ctx context.Context, h *http.Client, method, u string, q url.Values, ctype string, p []byte, limit int64) ([]byte, error) {
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var body io.Reader
	if p != nil {
		body = bytes.NewReader(p)
	}
	r, e := http.NewRequestWithContext(ctx, method, u, body)
	if e != nil {
		return nil, ErrObject
	}
	if ctype != "" {
		r.Header.Set("Content-Type", ctype)
	}
	response, e := h.Do(r)
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("Drive workspace request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusCreated {
		return nil, httpStatus(response.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if e != nil || int64(len(b)) > limit {
		return nil, ErrObject
	}
	return b, nil
}

var _ workspace.Store = (*Adapter)(nil)
