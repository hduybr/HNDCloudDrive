//go:build windows && amd64

package main

import (
	"context"
	"golang.org/x/oauth2"
	"hnd/clouddrive/auth"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestExplorerScope(t *testing.T) {
	for _, tc := range []struct {
		cmd, path string
		ok        bool
	}{
		{"add", "Z:\\#", true}, {"add", "Y:\\folder#", false}, {"copy", "Y:\\Bài 中文 #.txt#", true}, {"share", "Y:\\folder#", true}, {"copy", "C:\\Windows#", false}, {"copy", "Z:\\..\\test#", false}, {"copy", "Z:\\#", false}, {"share", "Z:\\a:b#", false}, {"add", "Z:\\", false}, {"share", "\\\\host\\share#", false},
	} {
		_, e := explorerPath("--explorer-"+tc.cmd, tc.path)
		if (e == nil) != tc.ok {
			t.Errorf("%+v", tc)
		}
	}
	for _, s := range []string{"https://drive.google.com.evil.test/a", "https://evil.test@drive.google.com/file", "file:///C:/", "http://drive.google.com/a"} {
		if validViewLink(s) {
			t.Fatal(s)
		}
	}
	if !validViewLink("https://docs.google.com/document/d/sample/edit") {
		t.Fatal("docs")
	}
}

type mockDriveRead func(*http.Request) (*http.Response, error)

func (m mockDriveRead) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }
func TestExplorerLinkLookup(t *testing.T) {
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	var body string
	http.DefaultTransport = mockDriveRead(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Host != "www.googleapis.com" || r.URL.Path != "/drive/v3/files" || !strings.Contains(r.URL.Query().Get("q"), "O\\'Brien") {
			t.Fatal("unexpected API request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	a := &auth.FullAccount{Token: &oauth2.Token{AccessToken: "test"}}
	item := `{"id":"sample","name":"O'Brien","mimeType":"text/plain","webViewLink":"https://drive.google.com/file/d/sample/view"}`
	for _, bad := range []string{`{"files":[]}`, `{"files":[` + item + "," + item + `]}`, `{"incompleteSearch":true,"files":[` + item + `]}`, `{"nextPageToken":"more","files":[` + item + `]}`} {
		body = bad
		if _, e := lookupDriveItem(context.Background(), a, "root", "O'Brien"); e == nil {
			t.Fatal("ambiguous item")
		}
	}
	body = `{"files":[` + item + `]}`
	x, e := lookupDriveItem(context.Background(), a, "root", "O'Brien")
	if e != nil || x.ID != "sample" {
		t.Fatal("unique item")
	}
}
