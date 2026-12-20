package gdrive

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"

	"golang.org/x/oauth2"
	"hnd/clouddrive/workspace"
)

type indexedFixture struct {
	*productDriveFixture
	pages map[string]indexFixturePage
	lists int
}

type indexFixturePage struct {
	Files            []map[string]any
	NextPageToken    string
	IncompleteSearch bool
}

func makeIndexedFixture(t *testing.T) (*indexedFixture, oauth2.TokenSource) {
	t.Helper()
	anchor := Binding{Scope: workspace.Scope{Workspace: "indexed-fixture", Document: WorkspaceIndexDocument}, FolderID: "app-parent", PermissionID: "verified"}
	return &indexedFixture{productDriveFixture: &productDriveFixture{t: t, anchor: anchor, files: map[string]map[string]any{}}},
		oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "fixture"})
}

func (f *indexedFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files" {
		f.lists++
		if r.URL.Host != "www.googleapis.com" || r.Header.Get("Authorization") != "Bearer fixture" {
			f.t.Fatal("wrong transport account")
		}
		q := r.URL.Query()
		if !strings.Contains(q.Get("q"), "'"+f.anchor.FolderID+"' in parents and trashed = false") ||
			!strings.Contains(q.Get("q"), "appProperties has { key='hndKind' and value='"+indexedDocumentKind+"' }") ||
			!strings.Contains(q.Get("q"), "value='document'") || q.Get("corpora") != "user" || q.Get("spaces") != "drive" || q.Get("pageSize") != "64" {
			f.t.Fatal("query not bound to private anchor")
		}
		cursor := q.Get("pageToken")
		if f.pages != nil {
			p, ok := f.pages[cursor]
			if !ok {
				f.t.Fatalf("unexpected index cursor %q", cursor)
			}
			return (&apiFixture{}).reply(200, p), nil
		}
		keys := make([]string, 0, len(f.files))
		for id := range f.files {
			keys = append(keys, id)
		}
		sort.Strings(keys)
		var page indexFixturePage
		for _, id := range keys {
			page.Files = append(page.Files, f.files[id])
		}
		return (&apiFixture{}).reply(200, page), nil
	}
	return f.productDriveFixture.RoundTrip(r)
}

func (f *indexedFixture) indexedRecord(name, id string) map[string]any {
	k, e := workspace.ProductDocumentKey(name)
	if e != nil {
		f.t.Fatal(e)
	}
	s := workspace.Scope{Workspace: f.anchor.Scope.Workspace, Document: k}
	return map[string]any{"id": id, "name": productFolderName(s), "mimeType": folderType,
		"parents": []string{f.anchor.FolderID}, "appProperties": indexedProps(s, name)}
}

func TestIndexedProductEnrollmentTwoFreshDocsAndLegacyReadOnly(t *testing.T) {
	f, src := makeIndexedFixture(t)
	ctx := context.Background()
	var expect []IndexedDocument
	for _, name := range []string{"Alpha 01.xlsx", "Beta.txt"} {
		d, e := prepareIndexedDocument(ctx, src, f.anchor, name, f)
		if e != nil {
			t.Fatal(e)
		}
		before := f.posts
		if _, e = openIndexedDocument(ctx, src, d, f, false); e == nil || f.posts != before {
			t.Fatal("discovery open created folder")
		}
		a, e := openIndexedDocument(ctx, src, d, f, true)
		if e != nil || a.binding != d.Folder.Document || a.indexedName != name || f.posts != before+1 {
			t.Fatal("act did not pin exact indexed doc", e)
		}
		if _, e = openIndexedDocument(ctx, src, d, f, true); e != nil || f.posts != before+1 {
			t.Fatal("same id not reused", e)
		}
		expect = append(expect, d)
	}
	key, _ := workspace.ProductDocumentKey("Legacy.txt")
	legacy, e := prepareDocumentFolder(ctx, src, f.anchor, key, f)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = openDocumentFolder(ctx, src, legacy, f, true); e != nil {
		t.Fatal(e)
	}
	got, e := listIndexedDocuments(ctx, src, f.anchor, expect, f)
	if e != nil || len(got) != 2 || f.posts != 3 {
		t.Fatalf("indexed list included legacy: %d %v", len(got), e)
	}
	for _, name := range []string{"ALPHA 01.xlsx", "Legacy.txt", "~$lock.xlsx", "stuff.TMP", "../path.txt"} {
		before := f.reserved
		if _, e = prepareIndexedDocument(ctx, src, f.anchor, name, f); e == nil || f.reserved != before || f.posts != 3 {
			t.Fatalf("duplicate/unsafe reservation for %s", name)
		}
	}
}

func TestIndexedProductConcurrentPreparationCannotAdoptWinner(t *testing.T) {
	f, src := makeIndexedFixture(t)
	ctx := context.Background()
	a, e := prepareIndexedDocument(ctx, src, f.anchor, "Alpha.xlsx", f)
	if e != nil {
		t.Fatal(e)
	}
	b, e := prepareIndexedDocument(ctx, src, f.anchor, "ALPHA.xlsx", f)
	if e != nil || a.Folder.Document.FolderID == b.Folder.Document.FolderID {
		t.Fatal("preconditions for two prior reservations", e)
	}
	if _, e = openIndexedDocument(ctx, src, a, f, true); e != nil {
		t.Fatal(e)
	}
	if _, e = openIndexedDocument(ctx, src, b, f, true); e == nil || f.posts != 1 {
		t.Fatal("second prepared folder reused/created after winner", e)
	}
	// If true distributed writes raced past visibility, the catalog must
	// reject both, not select a timestamp winner or a preferred spelling.
	f.files[b.Folder.Document.FolderID] = f.indexedRecord(b.Name, b.Folder.Document.FolderID)
	if got, e := listIndexedDocuments(ctx, src, f.anchor, nil, f); !errors.Is(e, ErrProductIndex) || got != nil {
		t.Fatal("duplicate index was usable", e)
	}
	if _, e = openIndexedDocument(ctx, src, a, f, false); !errors.Is(e, ErrProductIndex) || f.posts != 1 {
		t.Fatal("direct exact ID bypassed duplicate index fence", e)
	}
}

func TestIndexedProductPreviousIdentityAndWrongAccountFences(t *testing.T) {
	f, src := makeIndexedFixture(t)
	ctx := context.Background()
	a, e := prepareIndexedDocument(ctx, src, f.anchor, "Alpha.xlsx", f)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = openIndexedDocument(ctx, src, a, f, true); e != nil {
		t.Fatal(e)
	}
	prior := []IndexedDocument{a}
	id := a.Folder.Document.FolderID
	delete(f.files, id)
	if _, e = listIndexedDocuments(ctx, src, f.anchor, prior, f); !errors.Is(e, workspace.ErrIncomplete) {
		t.Fatal("missing observed binding accepted", e)
	}
	f.files[id] = f.indexedRecord("ALPHA.xlsx", id)
	if _, e = listIndexedDocuments(ctx, src, f.anchor, prior, f); !errors.Is(e, ErrProductIndex) {
		t.Fatal("same-key spelling mutation accepted", e)
	}
	if _, e = openIndexedDocument(ctx, src, a, f, true); e == nil || f.posts != 1 {
		t.Fatal("wrong metadata reopened or altered", e)
	}
	f.wrong = true
	n := f.lists
	if _, e = listIndexedDocuments(ctx, src, f.anchor, nil, f); e == nil || f.lists != n {
		t.Fatal("wrong account got folder listing", e)
	}
	f.wrong = false
	f.hideAnchor = true
	if _, e = listIndexedDocuments(ctx, src, f.anchor, nil, f); e == nil || f.lists != n {
		t.Fatal("missing anchor got folder listing", e)
	}
}

func TestIndexedProductMalformedAndIncompletePagesFailClosed(t *testing.T) {
	ctx := context.Background()
	for _, scenario := range []string{"wrong-parent", "wrong-name", "foreign-file", "repeat-object", "repeat-cursor", "incomplete", "capacity"} {
		t.Run(scenario, func(t *testing.T) {
			f, src := makeIndexedFixture(t)
			rec := f.indexedRecord("Alpha.xlsx", "doc1")
			f.pages = map[string]indexFixturePage{}
			switch scenario {
			case "wrong-parent":
				rec["parents"] = []string{"elsewhere"}
				f.pages[""] = indexFixturePage{Files: []map[string]any{rec}}
			case "wrong-name":
				props := rec["appProperties"].(map[string]string)
				props[indexedNameKey] = "OTHER.txt"
				f.pages[""] = indexFixturePage{Files: []map[string]any{rec}}
			case "foreign-file":
				rec["mimeType"] = binaryType
				f.pages[""] = indexFixturePage{Files: []map[string]any{rec}}
			case "repeat-object":
				f.pages[""] = indexFixturePage{Files: []map[string]any{rec}, NextPageToken: "p2"}
				f.pages["p2"] = indexFixturePage{Files: []map[string]any{rec}}
			case "repeat-cursor":
				f.pages[""] = indexFixturePage{NextPageToken: "p2"}
				f.pages["p2"] = indexFixturePage{NextPageToken: "p2"}
			case "incomplete":
				f.pages[""] = indexFixturePage{Files: []map[string]any{rec}, IncompleteSearch: true}
			case "capacity":
				items := make([]map[string]any, 0, maxIndexedDocuments+1)
				for i := 0; i <= maxIndexedDocuments; i++ {
					items = append(items, f.indexedRecord(fmt.Sprintf("File-%d.txt", i), fmt.Sprintf("doc-%d", i)))
				}
				f.pages[""] = indexFixturePage{Files: items}
			}
			if got, e := listIndexedDocuments(ctx, src, f.anchor, nil, f); e == nil || got != nil || f.posts != 0 || f.reserved != 0 {
				t.Fatal("invalid index returned records or writes", e)
			}
		})
	}
}

func TestIndexedProductCompletePagingAllowsNewBoundRecords(t *testing.T) {
	f, src := makeIndexedFixture(t)
	ctx := context.Background()
	f.pages = map[string]indexFixturePage{
		"":       {Files: []map[string]any{f.indexedRecord("Beta.txt", "b")}, NextPageToken: "cursor"},
		"cursor": {Files: []map[string]any{f.indexedRecord("Alpha.txt", "a")}},
	}
	got, e := listIndexedDocuments(ctx, src, f.anchor, nil, f)
	if e != nil || len(got) != 2 || f.lists != 2 || got[0].Folder.Document.Scope.Document >= got[1].Folder.Document.Scope.Document {
		t.Fatalf("good index %+v %v", got, e)
	}
	if _, e = listIndexedDocuments(ctx, src, f.anchor, got, f); e != nil {
		t.Fatal("checkpoint rejected on identical complete reload", e)
	}
}
