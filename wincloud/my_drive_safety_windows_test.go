//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"hnd/clouddrive/drive"
)

type myDriveTestTransport func(*http.Request) (*http.Response, error)

func (fn myDriveTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }
func jsonTestResponse(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}
func TestPersonalHydrationRejectsAccountChange(t *testing.T) {
	calls := 0
	client := drive.New(&http.Client{Transport: myDriveTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if !strings.HasSuffix(r.URL.Path, "/about") {
			t.Fatalf("unexpected file metadata or download before account verification: %s", r.URL)
		}
		return jsonTestResponse(`{"user":{"permissionId":"other-account"}}`), nil
	})})
	size := int64(3)
	f := drive.File{ID: "file-id", Version: "1", SHA256: strings.Repeat("a", 64), Size: &size}
	_, e := (personalHydration{client: client, account: "expected-account"}).Download(context.Background(), f)
	if e == nil || calls != 1 {
		t.Fatalf("cross-account hydration not stopped: calls=%d err=%v", calls, e)
	}
}
func TestPersonalHydrationRejectsRemoteChange(t *testing.T) {
	calls := 0
	client := drive.New(&http.Client{Transport: myDriveTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		switch {
		case strings.HasSuffix(r.URL.Path, "/about"):
			return jsonTestResponse(`{"user":{"permissionId":"expected-account"}}`), nil
		case strings.HasSuffix(r.URL.Path, "/files/file-id") && r.URL.Query().Get("alt") == "":
			return jsonTestResponse(`{"id":"file-id","name":"test.bin","mimeType":"application/octet-stream","version":"2","size":"3","sha256Checksum":"` + strings.Repeat("b", 64) + `","capabilities":{"canDownload":true}}`), nil
		default:
			t.Errorf("unexpected binary download while metadata changed: %s", r.URL)
			return jsonTestResponse("{}"), nil
		}
	})})
	size := int64(3)
	f := drive.File{ID: "file-id", Version: "1", MimeType: "application/octet-stream", SHA256: strings.Repeat("a", 64), Size: &size}
	_, e := (personalHydration{client: client, account: "expected-account"}).Download(context.Background(), f)
	if !errors.Is(e, drive.ErrRemoteChanged) || calls != 2 {
		t.Fatalf("stale personal file not refused: calls=%d err=%v", calls, e)
	}
}

func TestPersonalHydrationAllowsMetadataOnlyVersionChange(t *testing.T) {
	calls := 0
	client := drive.New(&http.Client{Transport: myDriveTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		switch {
		case strings.HasSuffix(r.URL.Path, "/about"):
			return jsonTestResponse(`{"user":{"permissionId":"expected-account"}}`), nil
		case strings.HasSuffix(r.URL.Path, "/files/file-id") && r.URL.Query().Get("alt") == "":
			return jsonTestResponse(`{"id":"file-id","mimeType":"application/octet-stream","version":"2","size":"3","sha256Checksum":"` + strings.Repeat("a", 64) + `","capabilities":{"canDownload":true}}`), nil
		case strings.HasSuffix(r.URL.Path, "/files/file-id") && r.URL.Query().Get("alt") == "media":
			return jsonTestResponse("abc"), nil
		default:
			t.Fatalf("unexpected metadata-only read: %v", r.URL)
			return nil, errors.New("unexpected request")
		}
	})})
	size := int64(3)
	f := drive.File{ID: "file-id", Version: "1", MimeType: "application/octet-stream", SHA256: strings.Repeat("a", 64), Size: &size}
	r, e := (personalHydration{client: client, account: "expected-account"}).Download(context.Background(), f)
	if e != nil {
		t.Fatalf("unchanged content was rejected: %v", e)
	}
	b, e := io.ReadAll(r)
	_ = r.Close()
	if e != nil || string(b) != "abc" || calls != 3 {
		t.Fatalf("metadata-only version update not tolerated: bytes=%q calls=%d err=%v", b, calls, e)
	}
}

func TestAtomicRecoveryRejectsUnboundQueue(t *testing.T) {
	size := int64(12)
	f := drive.File{ID: "owned-file", Name: "Doc.docx", MimeType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document", Version: "5", SHA256: strings.Repeat("b", 64), Size: &size}
	node := drive.NamespaceNode{File: f, Parent: "folder-id", LocalName: "Doc.docx"}
	i := localProjectionIntent{
		Key: "new-ntfs-key", Relative: "Doc.docx",
		Mutation: drive.NamespaceMutation{Kind: "update", ID: f.ID, Parent: "folder-id", Name: f.Name, Before: node, Size: 12, SHA256: strings.Repeat("c", 64)},
	}
	if !validAtomicPending(node, i, "Doc.docx") {
		t.Fatal("exact recovery baseline rejected")
	}
	changes := []struct {
		label  string
		change func(*localProjectionIntent)
	}{
		{"different remote version", func(x *localProjectionIntent) { x.Mutation.Before.File.Version = "6" }},
		{"different checksum", func(x *localProjectionIntent) { x.Mutation.Before.File.SHA256 = strings.Repeat("d", 64) }},
		{"different file identity", func(x *localProjectionIntent) { x.Mutation.ID = "different" }},
		{"wrong original name", func(x *localProjectionIntent) { x.Mutation.Before.LocalName = "docx_alias" }},
		{"wrong folder", func(x *localProjectionIntent) { x.Mutation.Parent = "another-folder" }},
		{"missing NTFS key", func(x *localProjectionIntent) { x.Key = "" }},
		{"wrong mutation kind", func(x *localProjectionIntent) { x.Mutation.Kind = "create" }},
	}
	for _, tt := range changes {
		t.Run(tt.label, func(t *testing.T) {
			x := i
			tt.change(&x)
			if validAtomicPending(node, x, "Doc.docx") {
				t.Fatal("unbound queued recovery was accepted")
			}
		})
	}
}
