package drive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"hnd/clouddrive/journal"
)

func TestConditionalWriterHTTPContract(t *testing.T) {
	var mu sync.Mutex
	current := fixture("base", "1")
	etag := "\"v1\""
	patches := 0
	stale := false
	wrongAck := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/files/file_A" {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("ETag", etag)
			json.NewEncoder(w).Encode(current)
		case http.MethodPatch:
			patches++
			if r.URL.Query().Get("uploadType") != "media" || r.Header.Get("If-Match") != etag || stale {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			b, e := io.ReadAll(r.Body)
			if e != nil {
				http.Error(w, "fixture failed", 400)
				return
			}
			current = fixture(string(b), "2")
			etag = "\"v2\""
			if wrongAck {
				json.NewEncoder(w).Encode(fixture("wrong", "2"))
				return
			}
			json.NewEncoder(w).Encode(current)
		default:
			w.WriteHeader(405)
		}
	}))
	defer server.Close()
	ctx := context.Background()
	c := &Client{http: server.Client(), base: server.URL}
	w := NewConditionalWriter(c)
	w.uploadBase = server.URL
	wanted := fixture("edit", "2")
	if _, err := w.Update(ctx, "file_A", "1", wanted.SHA256, *wanted.Size, strings.NewReader("edit")); !errors.Is(err, ErrConditionalUnverified) {
		t.Fatal("real-write gate failed", err)
	}
	w.verified = true // fixture only, never exported by production code
	mu.Lock()
	stale = true
	mu.Unlock()
	if _, err := w.Update(ctx, "file_A", "1", wanted.SHA256, *wanted.Size, strings.NewReader("edit")); !errors.Is(err, journal.ErrConflict) {
		t.Fatal("stale condition accepted", err)
	}
	mu.Lock()
	stale = false
	mu.Unlock()
	if _, err := w.Update(ctx, "file_A", "1", wanted.SHA256, *wanted.Size, strings.NewReader("edit")); err != nil {
		t.Fatal(err)
	}
	// Retry after an uncertain response. Identical bytes are acknowledged
	// without another PATCH, even though the previous version is stale.
	if _, err := w.Update(ctx, "file_A", "1", wanted.SHA256, *wanted.Size, strings.NewReader("edit")); err != nil {
		t.Fatal("idempotent retry", err)
	}
	mu.Lock()
	n := patches
	wrongAck = true
	mu.Unlock()
	if n != 2 {
		t.Fatal("duplicate patch", n)
	}
	newer := fixture("next", "3")
	if _, err := w.Update(ctx, "file_A", "2", newer.SHA256, *newer.Size, strings.NewReader("next")); err == nil {
		t.Fatal("wrong acknowledgement accepted")
	}
}
func TestChangesHTTPPaginationAndRemoved(t *testing.T) {
	f := fixture("base", "1")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			http.Error(w, "method", 400)
			return
		}
		switch r.URL.Path {
		case "/changes/startPageToken":
			fmt.Fprint(w, `{"startPageToken":"start"}`)
		case "/changes":
			switch r.URL.Query().Get("pageToken") {
			case "start":
				json.NewEncoder(w).Encode(ChangePage{Changes: []Change{{FileID: f.ID, File: &f}}, Next: "next"})
			case "next":
				json.NewEncoder(w).Encode(ChangePage{Changes: []Change{{FileID: f.ID, Removed: true}}, Start: "future"})
			case "bad":
				json.NewEncoder(w).Encode(ChangePage{Next: "bad"})
			default:
				http.Error(w, "bad", 400)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := &Client{http: server.Client(), base: server.URL}
	ctx := context.Background()
	token, err := c.StartToken(ctx)
	if err != nil || token != "start" {
		t.Fatal("initial token", err)
	}
	a, err := c.Changes(ctx, token)
	if err != nil || a.Next != "next" || len(a.Changes) != 1 {
		t.Fatal("first page", err)
	}
	b, err := c.Changes(ctx, a.Next)
	if err != nil || b.Start != "future" || len(b.Changes) != 1 || !b.Changes[0].Removed {
		t.Fatal("second page", err)
	}
	if _, err = c.Changes(ctx, "bad"); err == nil {
		t.Fatal("repeated page accepted")
	}
}
