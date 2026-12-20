package gdrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/oauth2"
	"hnd/clouddrive/workspace"
)

type productDriveFixture struct {
	t                       *testing.T
	anchor                  Binding
	files                   map[string]map[string]any
	reserved, posts         int
	wrong, hideAnchor, move bool
}

func (f *productDriveFixture) RoundTrip(req *http.Request) (*http.Response, error) {
	response := (&apiFixture{}).reply
	if req.URL.Host != "www.googleapis.com" || req.Header.Get("Authorization") != "Bearer fixture" {
		f.t.Fatal("authority mismatch")
	}
	const prefix = "/drive/v3/files/"
	switch {
	case req.Method == "GET" && req.URL.Path == "/drive/v3/about":
		id := f.anchor.PermissionID
		if f.wrong {
			id = "wrong"
		}
		return response(200, map[string]any{"user": map[string]string{"permissionId": id}}), nil
	case req.Method == "GET" && req.URL.Path == prefix+"generateIds":
		f.reserved++
		return response(200, map[string][]string{"ids": {fmt.Sprintf("nested-%d", f.reserved)}}), nil
	case req.Method == "GET" && req.URL.Path == prefix+f.anchor.FolderID:
		if f.hideAnchor {
			return response(404, nil), nil
		}
		return response(200, map[string]any{"id": f.anchor.FolderID, "name": rootName(f.anchor.Scope), "mimeType": folderType, "appProperties": props(f.anchor.Scope, "root", "", "", "")}), nil
	case req.Method == "GET" && strings.HasPrefix(req.URL.Path, prefix):
		id := strings.TrimPrefix(req.URL.Path, prefix)
		record := f.files[id]
		if record == nil {
			return response(404, nil), nil
		}
		if f.move {
			record = map[string]any{}
			for key, value := range f.files[id] {
				record[key] = value
			}
			record["parents"] = []string{"outside"}
		}
		return response(200, record), nil
	case req.Method == "POST" && req.URL.Path == "/drive/v3/files":
		f.posts++
		var record map[string]any
		if json.NewDecoder(req.Body).Decode(&record) != nil {
			f.t.Fatal("invalid fixture body")
		}
		id, _ := record["id"].(string)
		parents, _ := record["parents"].([]any)
		if len(parents) != 1 || parents[0] != f.anchor.FolderID || id == "" || id == f.anchor.FolderID {
			f.t.Fatal("unscoped document create")
		}
		if f.files[id] != nil {
			return response(409, nil), nil
		}
		f.files[id] = record
		return response(201, map[string]string{"id": id}), nil
	}
	return nil, errors.New("unexpected mock request")
}

func TestProductFolderTwoDocsAndScopedFailClosed(t *testing.T) {
	ctx := context.Background()
	src := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "fixture"})
	anchor := Binding{Scope: workspace.Scope{Workspace: "product", Document: WorkspaceIndexDocument}, FolderID: "anchor", PermissionID: "verified"}
	fake := &productDriveFixture{t: t, anchor: anchor, files: map[string]map[string]any{}}
	for _, digit := range []string{"a", "b"} {
		key := strings.Repeat(digit, 64)
		b, e := prepareDocumentFolder(ctx, src, anchor, key, fake)
		if e != nil {
			t.Fatal(e)
		}
		n := fake.posts
		if _, e = openDocumentFolder(ctx, src, b, fake, false); e == nil || fake.posts != n {
			t.Fatal("open must not create")
		}
		first, e := openDocumentFolder(ctx, src, b, fake, true)
		if e != nil || first.binding.Scope.Document != key || fake.posts != n+1 {
			t.Fatal("create did not verify exact scope", e)
		}
		if _, e = openDocumentFolder(ctx, src, b, fake, true); e != nil || fake.posts != n+1 {
			t.Fatal("same binding did not reopen without create", e)
		}
		fake.move = true
		if _, e = openDocumentFolder(ctx, src, b, fake, true); e == nil || fake.posts != n+1 {
			t.Fatal("out-of-anchor child accepted")
		}
		fake.move = false
	}
	if len(fake.files) != 2 || fake.posts != 2 || fake.reserved != 2 {
		t.Fatal("expected two exact document folders")
	}
	for _, bad := range []string{"anchor", "account"} {
		fake.hideAnchor = bad == "anchor"
		fake.wrong = bad == "account"
		if _, e := prepareDocumentFolder(ctx, src, anchor, strings.Repeat("3", 64), fake); e == nil || fake.reserved != 2 || fake.posts != 2 {
			t.Fatal("wrong account or missing anchor wrote")
		}
	}
}
