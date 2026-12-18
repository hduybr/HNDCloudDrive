//go:build windows && amd64

package wincloud

import (
	"context"
	"hnd/clouddrive/drive"
	"io"
	"net/http"
	"strings"
	"testing"
	"unsafe"
)

type fixtureViewerHTTP func(*http.Request) (*http.Response, error)

func (f fixtureViewerHTTP) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestViewerRejectsMutationsContentAndForeignHosts(t *testing.T) {
	tpt := viewerTransport{fixtureViewerHTTP(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected request sent"); return nil, nil })}
	for _, method := range []string{"POST", "PATCH", "PUT", "DELETE", "GET"} {
		for _, link := range []string{"https://www.googleapis.com/drive/v3/files", "https://www.googleapis.com/drive/v3/files/a?alt=media", "https://www.googleapis.com/drive/v3/files?alt=media", "http://www.googleapis.com/drive/v3/about", "https://other.example/drive/v3/files", "https://www.googleapis.com/upload/drive/v3/files"} {
			if method == "GET" && link == "https://www.googleapis.com/drive/v3/files" {
				continue
			}
			r, e := http.NewRequest(method, link, nil)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = tpt.RoundTrip(r); e == nil {
				t.Fatal("request accepted", method, link)
			}
		}
	}
}
func TestViewerFolderPagesAndQuota(t *testing.T) {
	calls := 0
	tpt := viewerTransport{fixtureViewerHTTP(func(r *http.Request) (*http.Response, error) {
		calls++
		var b string
		switch r.URL.Path {
		case "/drive/v3/about":
			b = `{"user":{"permissionId":"fixture"},"storageQuota":{"usage":"100","limit":"250"}}`
		case "/drive/v3/files":
			if r.URL.Query().Get("pageToken") == "next" {
				b = `{"files":[{"id":"second","name":"same","version":"1"}]}`
			} else {
				b = `{"nextPageToken":"next","files":[{"id":"first","name":"same","version":"2"}]}`
			}
		default:
			t.Fatal("unexpected endpoint")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(b))}, nil
	})}
	c := drive.New(&http.Client{Transport: tpt})
	q, e := c.AboutAccount(context.Background())
	if e != nil || q.Usage != 100 || q.Limit == nil || *q.Limit != 250 {
		t.Fatal("quota mismatch")
	}
	one, next, e := c.List(context.Background(), "root", "")
	if e != nil || len(one) != 1 || next != "next" {
		t.Fatal("first page")
	}
	two, next, e := c.List(context.Background(), "root", next)
	if e != nil || len(two) != 1 || two[0].ID == one[0].ID || next != "" || calls != 3 {
		t.Fatal("page identity")
	}
}
func TestViewerLabelsAndPicker(t *testing.T) {
	if cleanLabel("a\x00b\u202ec") != "a b c" {
		t.Fatal("control chars")
	}
	if unsafe.Sizeof(viewerOpenFile{}) != 152 {
		t.Fatal("OPENFILENAMEW ABI")
	}
}
