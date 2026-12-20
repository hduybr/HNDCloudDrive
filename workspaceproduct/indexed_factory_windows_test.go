//go:build windows

package workspaceproduct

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
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"hnd/clouddrive/workspace"
	"hnd/clouddrive/workspace/gdrive"
)

const indexedFixtureFolderType = "application/vnd.google-apps.folder"

type indexedNativeCloud struct {
	t                       *testing.T
	anchor                  gdrive.Binding
	meta                    map[string]map[string]any
	raw                     map[string][]byte
	ids, folders, revisions int
}

func (f *indexedNativeCloud) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.Host != "www.googleapis.com" || r.Header.Get("Authorization") != "Bearer synthetic-indexed-pc" {
		f.t.Fatal("unexpected authorization or real endpoint")
	}
	jsonReply := func(code int, v any) (*http.Response, error) {
		b, e := json.Marshal(v)
		if e != nil {
			return nil, e
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(b)), Header: http.Header{"Content-Type": {"application/json"}}}, nil
	}
	const files = "/drive/v3/files"
	if r.Method == http.MethodGet {
		switch {
		case r.URL.Path == "/drive/v3/about":
			return jsonReply(http.StatusOK, map[string]any{"user": map[string]string{"permissionId": f.anchor.PermissionID}})
		case r.URL.Path == files+"/generateIds":
			f.ids++
			return jsonReply(http.StatusOK, map[string][]string{"ids": {fmt.Sprintf("fixture-object-%04d", f.ids)}})
		case r.URL.Path == files:
			query := r.URL.Query().Get("q")
			parent, _, ok := strings.Cut(strings.TrimPrefix(query, "'"), "' in parents")
			if !ok || parent == "" {
				f.t.Fatal("unbound Drive list")
			}
			var records []map[string]any
			for _, row := range f.meta {
				parents, ok := row["parents"].([]any)
				if ok && len(parents) == 1 && parents[0] == parent {
					records = append(records, row)
				}
			}
			return jsonReply(http.StatusOK, map[string]any{"files": records})
		case strings.HasPrefix(r.URL.Path, files+"/"):
			id := strings.TrimPrefix(r.URL.Path, files+"/")
			row, ok := f.meta[id]
			if !ok {
				return jsonReply(http.StatusNotFound, nil)
			}
			if r.URL.Query().Get("alt") == "media" {
				b, ok := f.raw[id]
				if !ok {
					return jsonReply(http.StatusNotFound, nil)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(b)), Header: make(http.Header)}, nil
			}
			return jsonReply(http.StatusOK, row)
		}
	}
	var m map[string]any
	switch {
	case r.Method == http.MethodPost && r.URL.Path == files:
		if e := json.NewDecoder(r.Body).Decode(&m); e != nil {
			return nil, e
		}
		id, ok := m["id"].(string)
		parents, scoped := m["parents"].([]any)
		if !ok || !scoped || len(parents) != 1 || parents[0] != f.anchor.FolderID || m["mimeType"] != indexedFixtureFolderType {
			f.t.Fatal("attempted out-of-scope folder create")
		}
		prop := m["appProperties"].(map[string]any)
		if prop["hndKind"] != "indexed-document-v1" {
			f.t.Fatal("legacy folder would have been created")
		}
		if f.meta[id] != nil {
			return jsonReply(409, nil)
		}
		f.meta[id] = m
		f.folders++
		return jsonReply(http.StatusCreated, map[string]string{"id": id})
	case r.Method == http.MethodPost && r.URL.Path == "/upload/drive/v3/files":
		_, parts, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if e != nil {
			return nil, e
		}
		mr := multipart.NewReader(r.Body, parts["boundary"])
		part, e := mr.NextPart()
		if e != nil {
			return nil, e
		}
		if e = json.NewDecoder(part).Decode(&m); e != nil {
			return nil, e
		}
		part.Close()
		part, e = mr.NextPart()
		if e != nil {
			return nil, e
		}
		b, e := io.ReadAll(part)
		part.Close()
		if e != nil {
			return nil, e
		}
		id := m["id"].(string)
		parents := m["parents"].([]any)
		if len(parents) != 1 || parents[0] == f.anchor.FolderID || f.meta[parents[0].(string)] == nil {
			f.t.Fatal("revision placed outside its document child")
		}
		props := m["appProperties"].(map[string]any)
		hash, _ := content(b)
		if props["hndSHA256"] != hash {
			f.t.Fatal("uploaded snapshot disagrees with metadata")
		}
		if f.meta[id] != nil {
			return jsonReply(409, nil)
		}
		m["size"] = fmt.Sprint(len(b))
		m["sha256Checksum"] = hash
		m["capabilities"] = map[string]bool{"canDownload": true}
		f.meta[id] = m
		f.raw[id] = b
		f.revisions++
		return jsonReply(http.StatusCreated, map[string]string{"id": id})
	}
	return nil, errors.New("unexpected mock request")
}

func mockIndexedNativeCloud(t *testing.T) *indexedNativeCloud {
	t.Helper()
	scope := workspace.Scope{Workspace: "hnd-00112233445566778899aabbccddeeff", Document: gdrive.WorkspaceIndexDocument}
	anchor := gdrive.Binding{Scope: scope, PermissionID: "synthetic-account", FolderID: "exact-index-anchor"}
	world := &indexedNativeCloud{t: t, anchor: anchor, meta: map[string]map[string]any{}, raw: map[string][]byte{}}
	world.meta[anchor.FolderID] = map[string]any{"id": anchor.FolderID, "name": "HND CloudDrive " + scope.Workspace, "mimeType": indexedFixtureFolderType,
		"appProperties": map[string]string{"hndSchema": "1", "hndKind": "root", "hndWorkspace": scope.Workspace, "hndDocument": scope.Document}}
	actual := http.DefaultTransport
	http.DefaultTransport = world
	t.Cleanup(func() { http.DefaultTransport = actual })
	return world
}

func newNativeIndexedFixturePC(t *testing.T, anchor gdrive.Binding, owner bool) NativeWorkspace {
	t.Helper()
	root := t.TempDir()
	a, e := gdrive.CreateTrialState(filepath.Join(root, "DriveAnchor"), anchor)
	if e != nil {
		t.Fatal(e)
	}
	i, e := gdrive.CreateProductIndexState(filepath.Join(root, "RemoteIndex"), anchor)
	if e != nil {
		t.Fatal(e)
	}
	local, e := workspace.CreateProductLocal(filepath.Join(root, "Local"), anchor.Scope.Workspace)
	if e != nil {
		t.Fatal(e)
	}
	reg, remote := filepath.Join(root, "Inventory"), filepath.Join(root, "Remote")
	for _, dir := range []string{reg, remote} {
		if e = os.Mkdir(dir, 0700); e != nil {
			t.Fatal(e)
		}
	}
	key := func(dir string) string {
		k, e := workspace.GuardedLocalRootKey(dir)
		if e != nil {
			t.Fatal(e)
		}
		return k
	}
	return NativeWorkspace{RemoteIndex: i, AllowIndexedEnrollment: owner, StateDir: root, StateKey: key(root), RegistryDir: reg,
		RegistryKey: key(reg), RemoteDir: remote, RemoteKey: key(remote), Local: local, Anchor: a,
		Source: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "synthetic-indexed-pc"})}
}

func TestIndexedNativeFactoryOneAnchorTwoPCsNoUnmanagedAdoption(t *testing.T) {
	ctx := context.Background()
	cloud := mockIndexedNativeCloud(t)
	a, b := newNativeIndexedFixturePC(t, cloud.anchor, true), newNativeIndexedFixturePC(t, cloud.anchor, false)
	ca, e := BuildNativeCoordinator(a)
	if e != nil {
		t.Fatal(e)
	}
	cb, e := BuildNativeCoordinator(b)
	if e != nil {
		t.Fatal(e)
	}
	pathA, pathB := filepath.Join(a.Local.WorkDir(), "Ready.txt"), filepath.Join(b.Local.WorkDir(), "Ready.txt")
	if e = os.WriteFile(pathA, []byte("created-on-pc-a"), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := ca.Cycle(ctx); e != nil || r.Deferred != 1 || cloud.folders != 0 {
		t.Fatalf("native discovery didn't defer: %+v %v", r, e)
	}
	time.Sleep(discoveryDwell + 50*time.Millisecond)
	if r, e := ca.Cycle(ctx); e != nil || r.Published != 1 || cloud.folders != 1 || cloud.revisions != 1 {
		t.Fatalf("owner publish %+v %v", r, e)
	}

	if e = os.WriteFile(filepath.Join(b.Local.WorkDir(), "Local-only.txt"), []byte("do-not-send"), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := cb.Cycle(ctx); e != nil || r.Pulled != 1 || r.Skipped != 1 || cloud.folders != 1 || cloud.revisions != 1 {
		t.Fatalf("follower pull %+v %v", r, e)
	}
	if got, e := os.ReadFile(pathB); e != nil || string(got) != "created-on-pc-a" {
		t.Fatal("incorrect exact remote seed", e)
	}
	if e = os.WriteFile(pathB, []byte("edited-on-pc-b"), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := cb.Cycle(ctx); e != nil || r.Published != 1 || cloud.folders != 1 || cloud.revisions != 2 {
		t.Fatalf("follower edit %+v %v", r, e)
	}
	if r, e := ca.Cycle(ctx); e != nil || r.Pulled != 1 {
		t.Fatalf("owner pull %+v %v", r, e)
	}
	if got, e := os.ReadFile(pathA); e != nil || string(got) != "edited-on-pc-b" {
		t.Fatal("incorrect exact remote edit", e)
	}

	// A newly indexed child can exist before its creator's first upload.
	// Same-name bytes on the follower are not permission to seed it.
	other, e := gdrive.PrepareIndexedDocument(ctx, a.Source, cloud.anchor, "Remote-empty.txt")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = gdrive.ActivateIndexedDocument(ctx, a.Source, other); e != nil {
		t.Fatal(e)
	}
	conflict := filepath.Join(b.Local.WorkDir(), "Remote-empty.txt")
	if e = os.WriteFile(conflict, []byte("already-local"), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := cb.Cycle(ctx); e != nil || r.Conflicts != 1 || r.Published != 0 || cloud.revisions != 2 {
		t.Fatalf("unmanaged local file adoption %+v %v", r, e)
	}
	if got, e := os.ReadFile(conflict); e != nil || string(got) != "already-local" {
		t.Fatal("local unmanaged bytes overwritten", e)
	}

	promotion := b
	promotion.AllowIndexedEnrollment = true
	if _, e = BuildNativeCoordinator(promotion); !errors.Is(e, ErrScope) {
		t.Fatal("follower promoted without distinct authorized enrollment", e)
	}
	downgrade := b
	downgrade.RemoteIndex = nil
	if _, e = BuildNativeCoordinator(downgrade); !errors.Is(e, ErrScope) {
		t.Fatal("indexed factory downgraded into legacy", e)
	}
}

func TestIndexedNativeFactoryRejectsLegacyAndSwappedIndexBeforeProvider(t *testing.T) {
	ctx := context.Background()
	cloud := mockIndexedNativeCloud(t)
	a := newNativeIndexedFixturePC(t, cloud.anchor, true)
	legacy, _ := DocumentForName("Legacy.txt")
	if e := (NTFSRegistry{Dir: a.RegistryDir, Key: a.RegistryKey}).Bind(ctx, legacy); e != nil {
		t.Fatal(e)
	}
	if _, e := BuildNativeCoordinator(a); !errors.Is(e, ErrInventory) || cloud.ids != 0 {
		t.Fatal("existing legacy registry adopted", e)
	}

	b := newNativeIndexedFixturePC(t, cloud.anchor, false)
	if _, e := BuildNativeCoordinator(b); e != nil {
		t.Fatal(e)
	}
	replacement, e := gdrive.CreateProductIndexState(filepath.Join(b.StateDir, "OtherIndex"), cloud.anchor)
	if e != nil {
		t.Fatal(e)
	}
	b.RemoteIndex = replacement
	if _, e = BuildNativeCoordinator(b); !errors.Is(e, ErrScope) || cloud.ids != 0 {
		t.Fatal("same-anchor old pins disappeared via swap", e)
	}
}
