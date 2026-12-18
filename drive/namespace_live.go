package drive

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"hnd/clouddrive/journal"
)

// The test namespace owns only the freshly generated folder IDs and file ID.
// No path or remote ID supplied by a caller can authorize mutation.
type NamespaceReport struct {
	CloudFolder                                                                              string
	CreateStatus, ReplayStatus, RenameStatus, MoveStatus, StaleRenameStatus                  int
	IntentReopened, Created, ReplayUnique, Renamed, Moved, StaleRenameRejected, SameIdentity bool
}
type namespaceIntent struct {
	ID, Parent, Name, SHA256 string
	Size                     int64
}
type namespaceMeta struct {
	File
	Parents []string `json:"parents"`
}
type namespaceV2 struct {
	ID, Title, ETag, Version, MD5Checksum string
	Parents                               []struct{ ID string }
	Labels                                struct{ Trashed bool }
}

const namespaceFields = fields + ",parents"
const namespaceV2Fields = "id,title,etag,version,parents(id),labels(trashed),md5Checksum"

func (c *Client) newTestFolder(ctx context.Context, name, parent string) (File, error) {
	meta := map[string]any{"name": name, "mimeType": FolderMime}
	if parent != "" {
		meta["parents"] = []string{parent}
	}
	b, e := json.Marshal(meta)
	if e != nil {
		return File{}, e
	}
	q := url.Values{"fields": {fields}}
	res, e := transferRequest(ctx, c.http, http.MethodPost, c.base+"/files?"+q.Encode(), b, map[string]string{"Content-Type": "application/json; charset=UTF-8"})
	if e != nil {
		return File{}, e
	}
	defer res.Body.Close()
	var f File
	if (res.StatusCode != 200 && res.StatusCode != 201) || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&f) != nil || !validID(f.ID) || f.Name != name || f.MimeType != FolderMime || f.Trashed {
		return File{}, errors.New("new namespace folder not confirmed")
	}
	return f, nil
}
func (c *Client) namespaceMetadata(ctx context.Context, id string) (namespaceMeta, error) {
	var f namespaceMeta
	if !validID(id) {
		return f, errors.New("invalid namespace ID")
	}
	resp, e := c.request(ctx, "/files/"+id, url.Values{"fields": {namespaceFields}})
	if e != nil {
		return f, e
	}
	defer resp.Body.Close()
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&f) != nil || f.ID != id || f.Trashed || f.Version == "" || len(f.Parents) != 1 {
		return f, errors.New("invalid namespace metadata")
	}
	return f, nil
}
func matchesNamespace(f namespaceMeta, i namespaceIntent) bool {
	return f.ID == i.ID && f.Name == i.Name && len(f.Parents) == 1 && f.Parents[0] == i.Parent && !f.Trashed && f.Size != nil && *f.Size == i.Size && strings.EqualFold(f.SHA256, i.SHA256)
}
func (c *Client) namespaceV2Metadata(ctx context.Context, id string) (namespaceV2, error) {
	var v namespaceV2
	q := url.Values{"fields": {namespaceV2Fields}, "updateViewedDate": {"false"}}
	res, e := transferRequest(ctx, c.http, http.MethodGet, "https://www.googleapis.com/drive/v2/files/"+id+"?"+q.Encode(), nil, nil)
	if e != nil {
		return v, e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return v, statusError("v2 namespace metadata", res.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&v) != nil || v.ID != id || v.Labels.Trashed || len(v.Parents) != 1 || !strongTag(v.ETag) || v.Version == "" {
		return v, ErrConditionalUnverified
	}
	return v, nil
}
func (c *Client) checkNamespaceDestination(ctx context.Context, parent, name, id string) (int, error) {
	if !validID(parent) || !portableName(name) {
		return 0, errors.New("invalid namespace destination")
	}
	token := ""
	seen := map[string]bool{}
	count := 0
	for i := 0; i < 32; i++ {
		if seen[token] {
			return 0, errors.New("namespace pagination repeated")
		}
		seen[token] = true
		list, next, e := c.List(ctx, parent, token)
		if e != nil {
			return 0, e
		}
		for _, f := range list {
			if strings.EqualFold(f.Name, name) {
				if f.ID != id || f.Name != name {
					return 0, journal.ErrConflict
				}
				count++
			}
		}
		if next == "" {
			return count, nil
		}
		token = next
	}
	return 0, errors.New("namespace listing incomplete")
}
func (c *Client) postNamespaceFile(ctx context.Context, i namespaceIntent, body []byte) (int, error) {
	if !validID(i.ID) || !validID(i.Parent) || !portableName(i.Name) || int64(len(body)) != i.Size || hashContent(string(body)) != i.SHA256 {
		return 0, errors.New("invalid create snapshot")
	}
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	part, e := m.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/json; charset=UTF-8"}})
	if e != nil {
		return 0, e
	}
	if e = json.NewEncoder(part).Encode(map[string]any{"id": i.ID, "name": i.Name, "parents": []string{i.Parent}, "mimeType": "application/octet-stream"}); e != nil {
		return 0, e
	}
	part, e = m.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/octet-stream"}})
	if e != nil {
		return 0, e
	}
	if _, e = part.Write(body); e != nil {
		return 0, e
	}
	if e = m.Close(); e != nil {
		return 0, e
	}
	q := url.Values{"uploadType": {"multipart"}, "fields": {namespaceFields}}
	res, e := transferRequest(ctx, c.http, http.MethodPost, "https://www.googleapis.com/upload/drive/v3/files?"+q.Encode(), b.Bytes(), map[string]string{"Content-Type": "multipart/related; boundary=" + m.Boundary()})
	if e != nil {
		return 0, e
	}
	defer res.Body.Close()
	if res.StatusCode == 200 || res.StatusCode == 201 {
		var f namespaceMeta
		if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&f) != nil || !matchesNamespace(f, i) {
			return res.StatusCode, errors.New("create response not verified")
		}
	} else if res.StatusCode != 409 {
		return res.StatusCode, statusError("create file", res.StatusCode)
	}
	return res.StatusCode, nil
}
func (c *Client) patchNamespace(ctx context.Context, old, next namespaceIntent, tag string) (int, error) {
	if old.ID != next.ID || old.SHA256 != next.SHA256 || old.Size != next.Size || !validID(old.ID) || !validID(old.Parent) || !validID(next.Parent) || !portableName(next.Name) || !strongTag(tag) {
		return 0, errors.New("invalid namespace mutation")
	}
	q := url.Values{"fields": {namespaceV2Fields}, "updateViewedDate": {"false"}}
	meta := map[string]string{}
	if old.Name != next.Name {
		meta["title"] = next.Name
	}
	if old.Parent != next.Parent {
		q.Set("addParents", next.Parent)
		q.Set("removeParents", old.Parent)
	}
	body, e := json.Marshal(meta)
	if e != nil {
		return 0, e
	}
	res, e := transferRequest(ctx, c.http, http.MethodPatch, "https://www.googleapis.com/drive/v2/files/"+old.ID+"?"+q.Encode(), body, map[string]string{"Content-Type": "application/json; charset=UTF-8", "If-Match": tag})
	if e != nil {
		return 0, e
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	return res.StatusCode, nil
}
func (c *Client) confirmNamespace(ctx context.Context, i namespaceIntent) (namespaceMeta, error) {
	f, e := c.namespaceMetadata(ctx, i.ID)
	if e != nil {
		return f, e
	}
	if !matchesNamespace(f, i) {
		return f, journal.ErrConflict
	}
	return f, nil
}
func (c *Client) moveFixture(ctx context.Context, old, next namespaceIntent, md5sum string) (code int, usedTag string, err error) {
	if _, err = c.checkNamespaceDestination(ctx, next.Parent, next.Name, old.ID); err != nil {
		return
	}
	for attempt := 0; attempt < 4; attempt++ {
		if _, err = c.confirmNamespace(ctx, old); err != nil {
			return
		}
		var v namespaceV2
		v, err = c.namespaceV2Metadata(ctx, old.ID)
		if err != nil {
			return
		}
		if v.Title != old.Name || v.Parents[0].ID != old.Parent || !strings.EqualFold(v.MD5Checksum, md5sum) {
			return 0, "", journal.ErrConflict
		}
		usedTag = v.ETag
		code, err = c.patchNamespace(ctx, old, next, usedTag)
		if err != nil {
			return
		}
		if code == 412 {
			continue
		}
		if code != 200 {
			return code, usedTag, statusError("conditional namespace update", code)
		}
		_, err = c.confirmNamespace(ctx, next)
		return
	}
	return code, usedTag, journal.ErrConflict
}

// CheckNamespace creates two folders and one file solely for this test. The
// local creation intent is flushed and reopened before the first upload.
// The generated ID is retried to test duplicate suppression. Only after all
// metadata checks can the caller construct the scoped content writer.
func (c *Client) CheckNamespace(ctx context.Context, dir string) (out NamespaceReport, root File, scope *IsolatedRemote, final File, err error) {
	hc := *c.http
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c = &Client{http: &hc, base: c.base}
	var nonce [12]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return
	}
	root, err = c.newTestFolder(ctx, "HNDCloudDrive-namespace-"+hex.EncodeToString(nonce[:]), "")
	if err != nil {
		return
	}
	out.CloudFolder = root.Name
	sub, err := c.newTestFolder(ctx, "Tài liệu", root.ID)
	if err != nil {
		return
	}
	if sub.ID == root.ID {
		return out, root, nil, final, errors.New("fixture folder identity collision")
	}
	r, err := c.request(ctx, "/files/generateIds", url.Values{"count": {"1"}, "space": {"drive"}, "type": {"files"}})
	if err != nil {
		return
	}
	var ids struct {
		IDs []string `json:"ids"`
	}
	err = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&ids)
	r.Body.Close()
	if err != nil || len(ids.IDs) != 1 || !validID(ids.IDs[0]) || ids.IDs[0] == root.ID || ids.IDs[0] == sub.ID {
		return out, root, nil, final, errors.New("invalid generated namespace ID")
	}
	data := []byte("HND CloudDrive new file fixture\n")
	md := md5.Sum(data)
	md5sum := hex.EncodeToString(md[:])
	i := namespaceIntent{ID: ids.IDs[0], Parent: root.ID, Name: "New-file.txt", SHA256: hashContent(string(data)), Size: int64(len(data))}
	// The directory is created and owned by the test harness. Never replace
	// existing intents. Snapshot and intent remain for inspection/replay.
	p := filepath.Join(dir, "create-intent.json")
	intent, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return
	}
	err = json.NewEncoder(intent).Encode(i)
	if err == nil {
		err = intent.Sync()
	}
	err = errors.Join(err, intent.Close())
	if err != nil {
		return
	}
	snapshot, err := os.OpenFile(filepath.Join(dir, "create-snapshot.bin"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return
	}
	_, err = snapshot.Write(data)
	if err == nil {
		err = snapshot.Sync()
	}
	err = errors.Join(err, snapshot.Close())
	if err != nil {
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var loaded namespaceIntent
	if json.Unmarshal(raw, &loaded) != nil || loaded != i {
		return out, root, nil, final, errors.New("creation intent recovery mismatch")
	}
	data, err = os.ReadFile(filepath.Join(dir, "create-snapshot.bin"))
	if err != nil {
		return
	}
	if hashContent(string(data)) != i.SHA256 || int64(len(data)) != i.Size {
		return out, root, nil, final, errors.New("creation snapshot recovery mismatch")
	}
	out.IntentReopened = true
	if n, e := c.checkNamespaceDestination(ctx, root.ID, i.Name, i.ID); e != nil || n != 0 {
		return out, root, nil, final, errors.New("initial namespace destination not empty")
	}
	out.CreateStatus, err = c.postNamespaceFile(ctx, i, data)
	if err != nil {
		return
	}
	if out.CreateStatus != 200 && out.CreateStatus != 201 {
		return out, root, nil, final, errors.New("first creation not confirmed")
	}
	if _, err = c.confirmNamespace(ctx, i); err != nil {
		return
	}
	out.Created = true
	out.ReplayStatus, err = c.postNamespaceFile(ctx, loaded, data)
	if err != nil {
		return
	}
	if _, err = c.confirmNamespace(ctx, i); err != nil {
		return
	}
	n, err := c.checkNamespaceDestination(ctx, root.ID, i.Name, i.ID)
	if err != nil || n != 1 || out.ReplayStatus != 409 {
		return out, root, nil, final, errors.New("duplicate suppression not verified")
	}
	out.ReplayUnique = true
	renamed := i
	renamed.Name = "Đã đổi tên.txt"
	var tag string
	out.RenameStatus, tag, err = c.moveFixture(ctx, i, renamed, md5sum)
	if err != nil {
		return
	}
	out.Renamed = true
	stale := i
	stale.Name = "Stale-name.txt"
	out.StaleRenameStatus, err = c.patchNamespace(ctx, i, stale, tag)
	if err != nil {
		return
	}
	if _, e := c.confirmNamespace(ctx, renamed); e != nil || out.StaleRenameStatus != 412 {
		return out, root, nil, final, errors.New("stale rename protection not verified")
	}
	out.StaleRenameRejected = true
	moved := renamed
	moved.Parent = sub.ID
	out.MoveStatus, _, err = c.moveFixture(ctx, renamed, moved, md5sum)
	if err != nil {
		return
	}
	meta, err := c.confirmNamespace(ctx, moved)
	if err != nil {
		return
	}
	if n, e := c.checkNamespaceDestination(ctx, sub.ID, moved.Name, moved.ID); e != nil || n != 1 {
		return out, root, nil, final, errors.New("destination move not verified")
	}
	if n, e := c.checkNamespaceDestination(ctx, root.ID, renamed.Name, renamed.ID); e != nil || n != 0 {
		return out, root, nil, final, errors.New("source move not verified")
	}
	out.Moved = true
	out.SameIdentity = meta.ID == loaded.ID
	scope = &IsolatedRemote{Client: c, id: meta.ID, name: meta.Name, v2: "https://www.googleapis.com/drive/v2", upload2: "https://www.googleapis.com/upload/drive/v2"}
	final = meta.File
	return
}
