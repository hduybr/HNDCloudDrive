package gdrive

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
	"strings"
	"testing"

	"golang.org/x/oauth2"
	"hnd/clouddrive/journal"
	"hnd/clouddrive/workspace"
)

var testBinding = Binding{workspace.Scope{Workspace: "w", Document: "d"}, "account", "folder"}

type record struct {
	Meta    map[string]any
	Content []byte
}
type apiFixture struct {
	t                                                                                                                   *testing.T
	root                                                                                                                bool
	objects                                                                                                             map[string]record
	calls, allocated, posts, folders                                                                                    int
	loseCreate, afterCreateConflict, wrongAccount, badParent, corruptBody, loop, emptyFirst, incomplete, hide, redirect bool
}

func (a *apiFixture) reply(code int, data any) *http.Response {
	var b []byte
	if x, ok := data.([]byte); ok {
		b = x
	} else {
		b, _ = json.Marshal(data)
	}
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(b))}
}
func (a *apiFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	a.calls++
	if r.URL.Scheme != "https" || r.URL.Host != "www.googleapis.com" || r.Header.Get("Authorization") != "Bearer fixture" {
		a.t.Fatalf("bad request %v", r.URL)
	}
	path := r.URL.Path
	switch {
	case r.Method == "GET" && path == "/drive/v3/about":
		if a.redirect {
			z := a.reply(302, nil)
			z.Header.Set("Location", "https://example.invalid")
			return z, nil
		}
		id := testBinding.PermissionID
		if a.wrongAccount {
			id = "foreign"
		}
		return a.reply(200, map[string]any{"user": map[string]string{"permissionId": id}}), nil
	case r.Method == "GET" && path == "/drive/v3/files/"+testBinding.FolderID:
		if !a.root {
			return a.reply(404, nil), nil
		}
		return a.reply(200, map[string]any{"id": testBinding.FolderID, "name": rootName(testBinding.Scope), "mimeType": folderType, "appProperties": props(testBinding.Scope, "root", "", "", "")}), nil
	case r.Method == "GET" && path == "/drive/v3/files/generateIds":
		a.allocated++
		if r.URL.Query().Get("count") != "1" || r.URL.Query().Get("space") != "drive" {
			a.t.Fatal(r.URL)
		}
		id := fmt.Sprintf("object-%d", a.allocated)
		if !a.root {
			id = testBinding.FolderID
		}
		return a.reply(200, map[string]any{"ids": []string{id}}), nil
	case r.Method == "POST" && path == "/drive/v3/files":
		a.folders++
		var m map[string]any
		if json.NewDecoder(r.Body).Decode(&m) != nil || m["id"] != testBinding.FolderID || m["mimeType"] != folderType {
			a.t.Fatal("invalid root create")
		}
		a.root = true
		return a.reply(201, map[string]string{"id": testBinding.FolderID}), nil
	case r.Method == "POST" && path == "/upload/drive/v3/files":
		a.posts++
		ct, p, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if e != nil || ct != "multipart/related" || r.URL.Query().Get("uploadType") != "multipart" {
			a.t.Fatal("bad multipart content type", e)
		}
		multi := multipart.NewReader(r.Body, p["boundary"])
		meta, e := multi.NextPart()
		if e != nil {
			a.t.Fatal(e)
		}
		var m map[string]any
		if e = json.NewDecoder(meta).Decode(&m); e != nil {
			a.t.Fatal(e)
		}
		pd, e := multi.NextPart()
		if e != nil {
			a.t.Fatal(e)
		}
		body, e := io.ReadAll(pd)
		if e != nil {
			a.t.Fatal(e)
		}
		id, _ := m["id"].(string)
		if id == "" || len(m["parents"].([]any)) != 1 || m["parents"].([]any)[0] != testBinding.FolderID {
			a.t.Fatal("unexpected upload outside exact folder")
		}
		if _, ok := a.objects[id]; ok {
			return a.reply(409, nil), nil
		}
		m["capabilities"] = map[string]bool{"canDownload": true}
		m["size"] = fmt.Sprint(len(body))
		a.objects[id] = record{m, body}
		if a.loseCreate {
			a.loseCreate = false
			return nil, errors.New("lost response after server create")
		}
		if a.afterCreateConflict {
			return a.reply(409, nil), nil
		}
		return a.reply(201, map[string]string{"id": id}), nil
	case r.Method == "GET" && path == "/drive/v3/files":
		q := r.URL.Query()
		if q.Get("q") != "'folder' in parents and trashed = false" || q.Get("corpora") != "user" {
			a.t.Fatal("unscoped catalog", q)
		}
		if a.incomplete {
			return a.reply(200, map[string]any{"incompleteSearch": true}), nil
		}
		if a.loop || (a.emptyFirst && q.Get("pageToken") == "") {
			return a.reply(200, map[string]any{"files": []any{}, "nextPageToken": "later"}), nil
		}
		var out []any
		if !a.hide {
			for _, o := range a.objects {
				out = append(out, o.Meta)
			}
		}
		return a.reply(200, map[string]any{"files": out}), nil
	case r.Method == "GET" && strings.HasPrefix(path, "/drive/v3/files/"):
		id := strings.TrimPrefix(path, "/drive/v3/files/")
		o, ok := a.objects[id]
		if !ok {
			return a.reply(404, nil), nil
		}
		if r.URL.Query().Get("alt") == "media" {
			if a.corruptBody {
				return a.reply(200, bytes.Repeat([]byte("x"), len(o.Content))), nil
			}
			return a.reply(200, o.Content), nil
		}
		if a.badParent {
			m := map[string]any{}
			for k, v := range o.Meta {
				m[k] = v
			}
			m["parents"] = []string{"different"}
			return a.reply(200, m), nil
		}
		return a.reply(200, o.Meta), nil
	}
	a.t.Fatalf("unexpected network operation: %s %s", r.Method, r.URL)
	return nil, errors.New("unexpected network operation")
}
func fixture(t *testing.T) (*apiFixture, oauth2.TokenSource) {
	t.Helper()
	return &apiFixture{t: t, root: true, objects: map[string]record{}}, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "fixture"})
}

func TestGooglePublisherSameReservedIDAfterRestartAndLostReply(t *testing.T) {
	ctx := context.Background()
	f, tok := fixture(t)
	f.loseCreate = true
	a, e := open(ctx, tok, testBinding, f)
	if e != nil {
		t.Fatal(e)
	}
	qdir, idir := t.TempDir(), t.TempDir()
	q, e := journal.Open(qdir)
	if e != nil {
		t.Fatal(e)
	}
	j, e := q.Stage("note.txt", "", strings.NewReader("first version"))
	if e != nil {
		t.Fatal(e)
	}
	p := workspace.Publisher{Scope: testBinding.Scope, DocumentName: "note.txt", IntentDir: idir, Provider: a}
	if ok, e := q.FlushOne(ctx, p); ok || e == nil {
		t.Fatal("lost network response acknowledged")
	}
	a, e = open(ctx, tok, testBinding, f)
	if e != nil {
		t.Fatal(e)
	}
	q, e = journal.Open(qdir)
	if e != nil {
		t.Fatal(e)
	}
	pending, e := q.Pending()
	if e != nil || len(pending) != 1 || pending[0] != j {
		t.Fatal(pending, e)
	}
	p.Provider = a
	if ok, e := q.FlushOne(ctx, p); !ok || e != nil {
		t.Fatal(ok, e)
	}
	if f.posts != 1 || f.allocated != 1 || len(f.objects) != 1 {
		t.Fatal("duplicate or re-reserved ID", f.posts, f.allocated)
	}
	if _, e = a.Catalog(ctx); e != nil {
		t.Fatal(e)
	}
}

func TestGoogleAdapterRejectsUnboundReadsAndCatalogOnlyWrites(t *testing.T) {
	ctx := context.Background()
	f, tok := fixture(t)
	a, e := open(ctx, tok, testBinding, f)
	if e != nil {
		t.Fatal(e)
	}
	count := f.calls
	if _, _, e = a.Read(ctx, testBinding.Scope, "existing"); !errors.Is(e, ErrObject) || f.calls != count {
		t.Fatal("unbound read went to Drive")
	}
	q, e := journal.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	_, e = q.Stage("note.txt", "", strings.NewReader("data"))
	if e != nil {
		t.Fatal(e)
	}
	p := workspace.Publisher{Scope: testBinding.Scope, DocumentName: "note.txt", IntentDir: t.TempDir(), Provider: a}
	if ok, e := q.FlushOne(ctx, p); !ok || e != nil {
		t.Fatal(ok, e)
	}
	a, e = open(ctx, tok, testBinding, f)
	if e != nil {
		t.Fatal(e)
	}
	f.emptyFirst = true
	if _, e = a.Catalog(ctx); e != nil {
		t.Fatal("empty page with continuation was lost", e)
	}
	r, body, e := a.Read(ctx, testBinding.Scope, "object-1")
	if e != nil {
		t.Fatal(e)
	}
	body.Close()
	if e = a.Create(ctx, r, strings.NewReader("data")); !errors.Is(e, ErrObject) || f.posts != 1 {
		t.Fatal("catalog pin authorized creation")
	}
	f.loop = true
	if _, e = a.Catalog(ctx); !errors.Is(e, workspace.ErrIncomplete) {
		t.Fatal("token loop accepted", e)
	}
	f.loop = false
	f.incomplete = true
	if _, e = a.Catalog(ctx); !errors.Is(e, workspace.ErrIncomplete) {
		t.Fatal("incomplete listing accepted", e)
	}
	f.incomplete = false
	f.hide = true
	if _, e = a.Catalog(ctx); !errors.Is(e, workspace.ErrIncomplete) {
		t.Fatal("prior visible version was silently dropped", e)
	}
}
func TestGoogleEnrollmentAndWrongAccountFailClosed(t *testing.T) {
	ctx := context.Background()
	f, tok := fixture(t)
	f.root = false
	f.wrongAccount = true
	if _, e := prepare(ctx, tok, testBinding.PermissionID, testBinding.Scope, f); !errors.Is(e, ErrEnrollment) || f.allocated != 0 {
		t.Fatal("wrong account received ID", e)
	}
	f.wrongAccount = false
	b, e := prepare(ctx, tok, testBinding.PermissionID, testBinding.Scope, f)
	if e != nil || b != testBinding || f.folders != 0 {
		t.Fatal("prepare created folder or wrong binding", e)
	}
	a, e := activate(ctx, tok, b, f)
	if e != nil || f.folders != 1 {
		t.Fatal("failed to create exact folder", e)
	}
	if _, e = activate(ctx, tok, b, f); e != nil || f.folders != 1 {
		t.Fatal("retry created second folder", e)
	}
	f.wrongAccount = true
	if _, e = a.Reserve(ctx, b.Scope); !errors.Is(e, ErrEnrollment) || f.allocated != 1 {
		t.Fatal("wrong renewed account allowed", e)
	}
	f.wrongAccount = false
	f.redirect = true
	if _, e = a.Reserve(ctx, b.Scope); e == nil || f.allocated != 1 {
		t.Fatal("redirect followed or incorrectly allowed", e)
	}
}
func TestGoogleConflictRequiresExactParentAndBytesBeforeAck(t *testing.T) {
	for _, mode := range []string{"parent", "content", "verified replay"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			f, tok := fixture(t)
			f.afterCreateConflict = true
			f.badParent = mode == "parent"
			f.corruptBody = mode == "content"
			a, e := open(ctx, tok, testBinding, f)
			if e != nil {
				t.Fatal(e)
			}
			q, e := journal.Open(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			_, e = q.Stage("note.txt", "", strings.NewReader("right"))
			if e != nil {
				t.Fatal(e)
			}
			p := workspace.Publisher{Scope: testBinding.Scope, DocumentName: "note.txt", IntentDir: t.TempDir(), Provider: a}
			ok, e := q.FlushOne(ctx, p)
			if mode == "verified replay" {
				if !ok || e != nil {
					t.Fatal("valid replay not acknowledged", e)
				}
			} else if ok || !errors.Is(e, ErrObject) {
				t.Fatal("bad replay acknowledged", e)
			}
			if f.posts != 1 || f.allocated != 1 {
				t.Fatal("unexpected retry")
			}
		})
	}
}
