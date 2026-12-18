package drive

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestDriveHTTPMetadataListDownloadOffline(t *testing.T) {
	f := fixture("fixture content", "3")
	var metadata, lists, downloads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("unexpected mutation")
			http.Error(w, "bad", 400)
			return
		}
		switch r.URL.Path {
		case "/files/file_A":
			if r.URL.Query().Get("alt") == "media" {
				downloads.Add(1)
				fmt.Fprint(w, "fixture content")
				return
			}
			metadata.Add(1)
			json.NewEncoder(w).Encode(f)
		case "/files":
			lists.Add(1)
			if r.URL.Query().Get("q") != "'root' in parents and trashed = false" {
				t.Error("wrong folder filter")
			}
			next := "next"
			if r.URL.Query().Get("pageToken") == "next" {
				next = ""
			}
			json.NewEncoder(w).Encode(map[string]any{"files": []File{f}, "nextPageToken": next})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := &Client{http: server.Client(), base: server.URL}
	ctx := context.Background()
	a, next, e := client.List(ctx, "root", "")
	if e != nil || len(a) != 1 || next != "next" {
		t.Fatal("list failed")
	}
	_, next, e = client.List(ctx, "root", next)
	if e != nil || next != "" {
		t.Fatal("paging failed")
	}
	remote, e := client.Metadata(ctx, "file_A")
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	c, e := OpenCache(dir)
	if e != nil {
		t.Fatal(e)
	}
	check(t, c, remote, client, "fixture content")
	check(t, c, remote, client, "fixture content")
	server.Close()
	c, e = OpenCache(dir)
	if e != nil {
		t.Fatal(e)
	}
	r, _, e := c.OpenCached(ctx, "file_A")
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	b, e := io.ReadAll(r)
	if e != nil || string(b) != "fixture content" {
		t.Fatal("offline content mismatch")
	}
	if metadata.Load() != 1 || lists.Load() != 2 || downloads.Load() != 1 {
		t.Fatal("redundant network request")
	}
}
func TestDriveRejectsMismatchedIdentityAndIncompleteListing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/files" {
			fmt.Fprint(w, `{"incompleteSearch":true}`)
			return
		}
		json.NewEncoder(w).Encode(fixture("other", "1"))
	}))
	defer server.Close()
	client := &Client{http: server.Client(), base: server.URL}
	if _, e := client.Metadata(context.Background(), "file_B"); e == nil {
		t.Fatal("wrong file ID accepted")
	}
	if _, _, e := client.List(context.Background(), "root", ""); e == nil {
		t.Fatal("incomplete result accepted")
	}
}
