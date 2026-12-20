//go:build windows

package gdrive

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hnd/clouddrive/workspace"
)

type migrationFixture struct {
	*indexedFixture
	items map[string]map[string]record // child folder id -> exact object ids
}

func (f migrationFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	reply := (&apiFixture{}).reply
	if r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files" {
		q := r.URL.Query().Get("q")
		for id, entries := range f.items {
			if strings.HasPrefix(q, "'"+id+"' in parents and trashed = false") {
				page := indexFixturePage{}
				for _, entry := range entries {
					page.Files = append(page.Files, entry.Meta)
				}
				return reply(200, page), nil
			}
		}
	}
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/drive/v3/files/") {
		id := strings.TrimPrefix(r.URL.Path, "/drive/v3/files/")
		for _, entries := range f.items {
			if entry, ok := entries[id]; ok {
				if r.URL.Query().Get("alt") == "media" {
					return reply(200, entry.Content), nil
				}
				return reply(200, entry.Meta), nil
			}
		}
	}
	return f.indexedFixture.RoundTrip(r)
}

func (f migrationFixture) put(folder Binding, id, parent, text string) workspace.Revision {
	h := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	r := workspace.Revision{Scope: folder.Scope, ID: id, ObjectID: "object-" + id, Parent: parent,
		Content: workspace.Content{SHA256: h, Size: int64(len(text))}}
	if f.items[folder.FolderID] == nil {
		f.items[folder.FolderID] = map[string]record{}
	}
	f.items[folder.FolderID][r.ObjectID] = record{Meta: map[string]any{"id": r.ObjectID, "name": revisionName(r.ID),
		"mimeType": binaryType, "parents": []string{folder.FolderID}, "size": fmt.Sprint(r.Content.Size),
		"sha256Checksum": h, "capabilities": map[string]bool{"canDownload": true},
		"appProperties": props(folder.Scope, "revision", id, parent, h)}, Content: []byte(text)}
	return r
}

type migrationPeer struct {
	dir    string
	local  *workspace.ProductLocal
	index  *ProductIndexState
	remote string
}

func migrationTestPeer(t *testing.T, dir string, anchor Binding) migrationPeer {
	t.Helper()
	local, e := workspace.CreateProductLocal(filepath.Join(dir, "Native Work"), anchor.Scope.Workspace)
	if e != nil {
		t.Fatal(e)
	}
	out := migrationPeer{dir: dir, local: local, remote: filepath.Join(dir, "Remote")}
	if e = os.Mkdir(out.remote, 0700); e != nil {
		t.Fatal(e)
	}
	return out
}

func (p migrationPeer) bind(t *testing.T, name string, b Binding) *workspace.ProductDocument {
	t.Helper()
	account := fmt.Sprintf("%x", sha256.Sum256([]byte(b.PermissionID)))
	d, e := p.local.OpenRegisteredDocument(name, workspace.LedgerBinding{
		Scope: b.Scope, AccountKey: account, FolderID: b.FolderID, LocalRootKey: p.local.LocalRootKey(),
	})
	if e != nil {
		t.Fatal(e)
	}
	return d
}

type migrationReader interface {
	Catalog(ctx context.Context) (workspace.Catalog, error)
	Read(ctx context.Context, scope workspace.Scope, id string) (workspace.Revision, io.ReadCloser, error)
}

func migrationPull(t *testing.T, d *workspace.ProductDocument, reader migrationReader, expected workspace.Revision, wantBytes string) {
	t.Helper()
	ctx := context.Background()
	c, e := reader.Catalog(ctx)
	if e != nil {
		t.Fatal(e)
	}
	local, _, e := d.Read(ctx)
	if e != nil {
		t.Fatal(e)
	}
	dec, e := c.Plan(local)
	if e != nil || dec.Action != workspace.Pull || dec.Head != expected {
		t.Fatalf("wrong pull %+v: %v", dec, e)
	}
	got, body, e := reader.Read(ctx, dec.Head.Scope, dec.Head.ObjectID)
	if e != nil || got != expected {
		t.Fatal("wrong read identity", e)
	}
	defer body.Close()
	if e = d.Apply(ctx, dec, body); e != nil {
		t.Fatal(e)
	}
	fresh, bytes, e := d.Read(ctx)
	if e != nil || fresh.Applied != expected.ID || string(bytes) != wantBytes {
		t.Fatalf("materialization or durable receipt mismatch %+v, %q, %v", fresh, bytes, e)
	}
}

func TestIndependentIndexMigrationExistingLegacyAndTwoNativePeers(t *testing.T) {
	ctx := context.Background()
	indexed, tok := makeIndexedFixture(t)
	f := migrationFixture{indexed, map[string]map[string]record{}}
	old := migrationTestPeer(t, t.TempDir(), f.anchor)
	const legacyName = "Legacy Report.txt"
	legacyKey, _ := workspace.ProductDocumentKey(legacyName)
	legacy, e := prepareDocumentFolder(ctx, tok, f.anchor, legacyKey, f)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = CreateTrialState(filepath.Join(old.remote, legacyKey), legacy.Document); e != nil {
		t.Fatal(e)
	}
	if _, e = openDocumentFolder(ctx, tok, legacy, f, true); e != nil {
		t.Fatal(e)
	}
	first := f.put(legacy.Document, "legacy-first", "", "older-file")
	lp, e := openSealedDocument(ctx, tok, old.remote, f.anchor, legacyKey, false, f)
	if e != nil {
		t.Fatal(e)
	}
	migrationPull(t, old.bind(t, legacyName, legacy.Document), lp, first, "older-file")

	// Fresh second NTFS peer has independent DPAPI/roots but receives the
	// same bound fixture anchor via the simulated trusted enrollment.
	second := migrationTestPeer(t, t.TempDir(), f.anchor)
	if old.local.LocalRootKey() == second.local.LocalRootKey() {
		t.Fatal("peers must not share local identity")
	}
	for _, p := range []*migrationPeer{&old, &second} {
		p.index, e = CreateProductIndexState(filepath.Join(p.dir, "IndexState"), f.anchor)
		if e != nil {
			t.Fatal(e)
		}
		got, er := p.index.refresh(ctx, tok, f)
		if er != nil || len(got) != 0 {
			t.Fatalf("legacy unexpectedly exposed in new index: %v", er)
		}
	}
	before := f.reserved
	if _, e = prepareIndexedDocument(ctx, tok, f.anchor, strings.ToUpper(legacyName), f); !errors.Is(e, ErrProductIndex) || f.reserved != before {
		t.Fatal("migration attempted to re-index or duplicate old document", e)
	}
	nextLegacy := f.put(legacy.Document, "legacy-reopen", first.ID, "older-updated")
	reopen, e := openSealedDocument(ctx, tok, old.remote, f.anchor, legacyKey, false, f)
	if e != nil {
		t.Fatal(e)
	}
	migrationPull(t, old.bind(t, legacyName, legacy.Document), reopen, nextLegacy, "older-updated")

	const name = "New Report.txt"
	entry, e := prepareIndexedDocument(ctx, tok, f.anchor, name, f)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = openIndexedDocument(ctx, tok, entry, f, true); e != nil {
		t.Fatal(e)
	}
	expected := f.put(entry.Folder.Document, "indexed-first", "", "shared-sample")
	for _, p := range []*migrationPeer{&old, &second} {
		got, e := p.index.refresh(ctx, tok, f)
		if e != nil || len(got) != 1 || got[0] != entry {
			t.Fatal("peer did not learn exact newly indexed folder", e)
		}
		key := entry.Folder.Document.Scope.Document
		s, e := CreateTrialState(filepath.Join(p.remote, key), entry.Folder.Document)
		if e != nil {
			t.Fatal(e)
		}
		a, e := openIndexedDocument(ctx, tok, got[0], f, false)
		if e != nil {
			t.Fatal(e)
		}
		migrationPull(t, p.bind(t, name, entry.Folder.Document), &SealedDocument{adapter: a, state: s}, expected, "shared-sample")
		opened, e := OpenProductIndexState(filepath.Join(p.dir, "IndexState"), f.anchor)
		if e != nil {
			t.Fatal(e)
		}
		p.index = opened
		pins, e := p.index.Load()
		if e != nil || len(pins) != 1 || pins[0] != entry {
			t.Fatal("reopened peer lost exact index checkpoint", e)
		}
	}
	if _, e = os.Stat(filepath.Join(second.local.WorkDir(), legacyName)); !os.IsNotExist(e) {
		t.Fatal("second peer adopted old unindexed file")
	}
	for _, block := range []string{"wrong-account", "missing-anchor", "missing-indexed-child"} {
		f.wrong, f.hideAnchor = block == "wrong-account", block == "missing-anchor"
		if block == "missing-indexed-child" {
			delete(f.files, entry.Folder.Document.FolderID)
		}
		n := f.posts
		if got, e := second.index.refresh(ctx, tok, f); e == nil || got != nil || f.posts != n {
			t.Fatalf("peer performed action with %s: %v", block, e)
		}
		pins, e := second.index.Load()
		if e != nil || len(pins) != 1 || pins[0] != entry {
			t.Fatal("failed refresh rolled back checkpoint", e)
		}
	}
	if f.posts != 2 || f.reserved != 2 {
		t.Fatalf("migration or second peer made unexpected writes: %d %d", f.posts, f.reserved)
	}
}
