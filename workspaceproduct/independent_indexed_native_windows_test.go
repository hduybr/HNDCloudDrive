//go:build windows

package workspaceproduct_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"hnd/clouddrive/workspace"
	"hnd/clouddrive/workspace/gdrive"
	product "hnd/clouddrive/workspaceproduct"
)

const qaIndexAnchor = "sealed-fake-anchor"
const qaIndexWorkspace = "sealed-cross-peer-fixture"
const qaIndexAccount = "fixture-principal"
const qaIndexFile = "Lesson report.txt"
const qaNoEnroll = "secondary-only.txt"

type qaIndexMeta struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	MimeType      string            `json:"mimeType"`
	Parents       []string          `json:"parents,omitempty"`
	Trashed       bool              `json:"trashed,omitempty"`
	Size          string            `json:"size,omitempty"`
	AppProperties map[string]string `json:"appProperties"`
	Capabilities  *struct {
		CanDownload bool `json:"canDownload"`
	} `json:"capabilities,omitempty"`
}
type qaIndexObject struct {
	meta qaIndexMeta
	body []byte
}
type qaIndexCloud struct {
	t                                        *testing.T
	entries                                  map[string]qaIndexObject
	reservations, folderCreates, fileCreates int
	ambiguous, hide, wrong                   bool
}

func qaIndexResponse(code int, data any) (*http.Response, error) {
	var v []byte
	if b, ok := data.([]byte); ok {
		v = b
	} else if data != nil {
		v, _ = json.Marshal(data)
	}
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(v))}, nil
}
func qaIndexProps(kind, doc string) map[string]string {
	return map[string]string{"hndSchema": "1", "hndKind": kind, "hndWorkspace": qaIndexWorkspace, "hndDocument": doc}
}
func qaIndexFolder(m qaIndexMeta, parent string) bool {
	return m.MimeType == "application/vnd.google-apps.folder" && len(m.Parents) == 1 && m.Parents[0] == parent
}
func (f *qaIndexCloud) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.Host != "www.googleapis.com" || r.Header.Get("Authorization") != "Bearer fixture-only" {
		f.t.Fatal("remote operation did not use the synthetic account lease")
	}
	if r.Method != "GET" && r.Method != "POST" {
		f.t.Fatalf("unexpected cloud write verb %q", r.Method)
	}
	const files = "/drive/v3/files"
	switch {
	case r.Method == "GET" && r.URL.Path == "/drive/v3/about":
		id := qaIndexAccount
		if f.wrong {
			id = "foreign-principal"
		}
		return qaIndexResponse(200, map[string]any{"user": map[string]string{"permissionId": id}})
	case r.Method == "GET" && r.URL.Path == files+"/generateIds":
		f.reservations++
		return qaIndexResponse(200, map[string][]string{"ids": {fmt.Sprintf("generated-%03d", f.reservations)}})
	case r.Method == "GET" && r.URL.Path == files+"/"+qaIndexAnchor:
		return qaIndexResponse(200, qaIndexMeta{ID: qaIndexAnchor, Name: "HND CloudDrive " + qaIndexWorkspace, MimeType: "application/vnd.google-apps.folder", AppProperties: qaIndexProps("root", gdrive.WorkspaceIndexDocument)})
	case r.Method == "GET" && r.URL.Path == files:
		query := r.URL.Query().Get("q")
		q := strings.Split(query, "'")
		if len(q) < 3 || q[0] != "" || r.URL.Query().Get("corpora") != "user" {
			f.t.Fatal("unscoped cloud list")
		}
		parent := q[1]
		index := parent == qaIndexAnchor
		if !index && !qaIndexFolder(f.entries[parent].meta, qaIndexAnchor) {
			f.t.Fatal("catalog read a foreign or nonexistent parent")
		}
		if index && !strings.Contains(query, "indexed-document-v1") {
			f.t.Fatal("index query not purpose scoped")
		}
		records := []qaIndexMeta{}
		for _, o := range f.entries {
			if len(o.meta.Parents) != 1 || o.meta.Parents[0] != parent {
				continue
			}
			if index && f.hide {
				continue
			}
			records = append(records, o.meta)
			if index && f.ambiguous {
				duplicate := o.meta
				duplicate.ID = "ambiguous-shadow"
				records = append(records, duplicate)
			}
		}
		sort.Slice(records, func(i, j int) bool { return records[i].ID < records[j].ID })
		return qaIndexResponse(200, map[string]any{"files": records})
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, files+"/"):
		id := strings.TrimPrefix(r.URL.Path, files+"/")
		if strings.HasPrefix(id, "private-") {
			f.t.Fatal("product attempted unrelated Drive content")
		}
		o, ok := f.entries[id]
		if !ok {
			return qaIndexResponse(404, nil)
		}
		if r.URL.Query().Get("alt") == "media" {
			if o.meta.MimeType != "application/octet-stream" {
				f.t.Fatal("folder body read")
			}
			return qaIndexResponse(200, o.body)
		}
		return qaIndexResponse(200, o.meta)
	case r.Method == "POST" && r.URL.Path == files:
		var m qaIndexMeta
		if json.NewDecoder(r.Body).Decode(&m) != nil || m.ID == "" || !qaIndexFolder(m, qaIndexAnchor) ||
			m.AppProperties["hndKind"] != "indexed-document-v1" || m.AppProperties["hndLocalName"] != qaIndexFile {
			f.t.Fatal("folder creation was not scoped to a known generated sample")
		}
		if _, ok := f.entries[m.ID]; ok {
			return qaIndexResponse(409, nil)
		}
		f.folderCreates++
		f.entries[m.ID] = qaIndexObject{meta: m}
		return qaIndexResponse(201, map[string]string{"id": m.ID})
	case r.Method == "POST" && r.URL.Path == "/upload"+files:
		typ, args, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if e != nil || typ != "multipart/related" || r.URL.Query().Get("uploadType") != "multipart" {
			f.t.Fatal("unexpected media protocol", e)
		}
		parts := multipart.NewReader(r.Body, args["boundary"])
		p, e := parts.NextPart()
		if e != nil {
			f.t.Fatal(e)
		}
		var m qaIndexMeta
		if e = json.NewDecoder(p).Decode(&m); e != nil || m.ID == "" || m.MimeType != "application/octet-stream" || len(m.Parents) != 1 || m.AppProperties["hndKind"] != "revision" {
			f.t.Fatal("unexpected media metadata", e)
		}
		folder := f.entries[m.Parents[0]].meta
		if !qaIndexFolder(folder, qaIndexAnchor) || folder.AppProperties["hndDocument"] != m.AppProperties["hndDocument"] {
			f.t.Fatal("revision would cross its exact child folder")
		}
		part, e := parts.NextPart()
		if e != nil {
			f.t.Fatal(e)
		}
		b, e := io.ReadAll(io.LimitReader(part, 4097))
		if e != nil || len(b) > 4096 || qaSum(b).SHA256 != m.AppProperties["hndSHA256"] {
			f.t.Fatal("unexpected fixture upload bytes", e)
		}
		if _, ok := f.entries[m.ID]; ok {
			return qaIndexResponse(409, nil)
		}
		m.Size = fmt.Sprint(len(b))
		v := struct {
			CanDownload bool `json:"canDownload"`
		}{true}
		m.Capabilities = &v
		f.fileCreates++
		f.entries[m.ID] = qaIndexObject{meta: m, body: b}
		return qaIndexResponse(201, map[string]string{"id": m.ID})
	default:
		f.t.Fatalf("unexpected fake provider route: %s %s", r.Method, r.URL.Path)
	}
	return nil, errors.New("unexpected mock route")
}

type qaIndexPeer struct {
	home, work  string
	coordinator *product.Coordinator
	index       *gdrive.ProductIndexState
}

func qaIndexNewPeer(t *testing.T, root string, allowEnroll bool) *qaIndexPeer {
	t.Helper()
	if e := os.Mkdir(root, 0700); e != nil {
		t.Fatal(e)
	}
	binding := gdrive.Binding{Scope: workspace.Scope{Workspace: qaIndexWorkspace, Document: gdrive.WorkspaceIndexDocument}, PermissionID: qaIndexAccount, FolderID: qaIndexAnchor}
	local, e := workspace.CreateProductLocal(filepath.Join(root, "local"), qaIndexWorkspace)
	if e != nil {
		t.Fatal(e)
	}
	anchor, e := gdrive.CreateTrialState(filepath.Join(root, "anchor"), binding)
	if e != nil {
		t.Fatal(e)
	}
	index, e := gdrive.CreateProductIndexState(filepath.Join(root, "index"), binding)
	if e != nil {
		t.Fatal(e)
	}
	keys := map[string]string{}
	for _, n := range []string{"state", "registry", "remote"} {
		path := filepath.Join(root, n)
		if e = os.Mkdir(path, 0700); e != nil {
			t.Fatal(e)
		}
		keys[n], e = workspace.GuardedLocalRootKey(path)
		if e != nil {
			t.Fatal(e)
		}
	}
	n := product.NativeWorkspace{
		StateDir: filepath.Join(root, "state"), StateKey: keys["state"],
		RegistryDir: filepath.Join(root, "registry"), RegistryKey: keys["registry"],
		RemoteDir: filepath.Join(root, "remote"), RemoteKey: keys["remote"],
		Local: local, Anchor: anchor, Source: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "fixture-only"}),
		RemoteIndex: index, AllowIndexedEnrollment: allowEnroll,
	}
	c, e := product.BuildNativeCoordinator(n)
	if e != nil {
		t.Fatal(e)
	}
	return &qaIndexPeer{root, local.WorkDir(), c, index}
}
func (p *qaIndexPeer) path(name string) string { return filepath.Join(p.work, name) }
func (p *qaIndexPeer) write(t *testing.T, name, body string) {
	t.Helper()
	if e := os.WriteFile(p.path(name), []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
}
func (p *qaIndexPeer) check(t *testing.T, name, body string) {
	t.Helper()
	if b, e := os.ReadFile(p.path(name)); e != nil || string(b) != body {
		t.Fatalf("ordinary working file mismatch: %q %v", b, e)
	}
}
func (p *qaIndexPeer) step(t *testing.T) product.Report {
	t.Helper()
	r, e := p.coordinator.Cycle(context.Background())
	if e != nil {
		t.Fatalf("native indexed cycle: %+v %v", r, e)
	}
	if r.Deferred > 0 {
		time.Sleep(850 * time.Millisecond)
		n, e := p.coordinator.Cycle(context.Background())
		if e != nil {
			t.Fatalf("settled indexed cycle: %+v %v", n, e)
		}
		n.Published += r.Published
		n.Pulled += r.Pulled
		return n
	}
	return r
}

func TestIndependentTwoNativePeersDiscoverExactSealedRemoteIndex(t *testing.T) {
	// The default transport is completely replaced in this test process. No
	// request can leave the in-memory fake, and no real auth store is accessed.
	old := http.DefaultTransport
	f := &qaIndexCloud{t: t, entries: map[string]qaIndexObject{}}
	http.DefaultTransport = f
	t.Cleanup(func() { http.DefaultTransport = old })
	top := t.TempDir()
	a := qaIndexNewPeer(t, filepath.Join(top, "peer-a"), true)
	b := qaIndexNewPeer(t, filepath.Join(top, "peer-b"), false)
	c := qaIndexNewPeer(t, filepath.Join(top, "peer-c-already-has-copy"), false)
	c.write(t, qaIndexFile, "local-c")
	if r := b.step(t); r.Published != 0 || r.Pulled != 0 || f.folderCreates != 0 || f.fileCreates != 0 {
		t.Fatal("empty independently enrolled peer mutated the remote")
	}
	a.write(t, qaIndexFile, "from-a")
	if r := a.step(t); r.Published != 1 || f.folderCreates != 1 || f.fileCreates != 1 {
		t.Fatalf("A didn't create exactly one catalogued child and revision: %+v", r)
	}
	if r := b.step(t); r.Pulled != 1 || f.folderCreates != 1 || f.fileCreates != 1 {
		t.Fatalf("B couldn't discover/read A's new ordinary document without creating another folder: %+v", r)
	}
	b.check(t, qaIndexFile, "from-a")
	a.check(t, qaIndexFile, "from-a")
	if r := c.step(t); r.Conflicts != 1 || r.Published != 0 || r.Pulled != 0 || f.folderCreates != 1 || f.fileCreates != 1 {
		t.Fatalf("a discovered remote name incorrectly adopted a local file: %+v", r)
	}
	c.check(t, qaIndexFile, "local-c")
	b.write(t, qaIndexFile, "from-b")
	if r := b.step(t); r.Published != 1 || f.folderCreates != 1 || f.fileCreates != 2 {
		t.Fatalf("secondary cannot write an existing exact indexed document: %+v", r)
	}
	if r := a.step(t); r.Pulled != 1 || f.folderCreates != 1 || f.fileCreates != 2 {
		t.Fatalf("primary didn't read edited secondary bytes correctly: %+v", r)
	}
	a.check(t, qaIndexFile, "from-b")
	// Independent protected checkpoint (not a shared in-memory inventory).
	binding := gdrive.Binding{Scope: workspace.Scope{Workspace: qaIndexWorkspace, Document: gdrive.WorkspaceIndexDocument}, PermissionID: qaIndexAccount, FolderID: qaIndexAnchor}
	restored, e := gdrive.OpenProductIndexState(filepath.Join(b.home, "index"), binding)
	if e != nil {
		t.Fatal(e)
	}
	if prior, e := restored.Load(); e != nil || len(prior) != 1 || prior[0].Name != qaIndexFile {
		t.Fatalf("B didn't persist remote-only identity: %v", e)
	}
	a.write(t, qaIndexFile, "hold-a")
	for _, mode := range []string{"missing", "duplicate", "wrong-account"} {
		f.hide = mode == "missing"
		f.ambiguous = mode == "duplicate"
		f.wrong = mode == "wrong-account"
		if r, e := a.coordinator.Cycle(context.Background()); e == nil || r.Published != 0 || r.Pulled != 0 || f.folderCreates != 1 || f.fileCreates != 2 {
			t.Fatalf("invalid index or principal escaped to writes: %s: %+v %v", mode, r, e)
		}
		a.check(t, qaIndexFile, "hold-a")
		b.check(t, qaIndexFile, "from-b")
	}
	f.hide = false
	f.ambiguous = false
	f.wrong = false
	b.write(t, qaNoEnroll, "stay-only-local")
	for i := 0; i < 2; i++ {
		_, _ = b.coordinator.Cycle(context.Background())
		if f.folderCreates != 1 || f.fileCreates != 2 {
			t.Fatal("secondary tried to enroll a new Drive child")
		}
		if i == 0 {
			time.Sleep(850 * time.Millisecond)
		}
	}
	b.check(t, qaNoEnroll, "stay-only-local")
	if r := a.step(t); r.Published != 1 || f.folderCreates != 1 || f.fileCreates != 3 {
		t.Fatalf("verified complete index didn't restore progress: %+v", r)
	}
}
