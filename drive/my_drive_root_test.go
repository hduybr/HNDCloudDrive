package drive

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMyDriveRootResolvesAliasWithoutMutations(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/files/root" || r.URL.Query().Get("fields") != "id,mimeType,trashed" {
			t.Errorf("unexpected request to My Drive: %s %s", r.Method, r.URL)
			http.Error(w, "invalid request", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"actual-root-123","mimeType":"application/vnd.google-apps.folder","trashed":false}`))
	}))
	defer server.Close()
	c := &Client{http: server.Client(), base: server.URL}
	root, e := c.MyDriveRoot(context.Background())
	if e != nil || root != "actual-root-123" {
		t.Fatalf("root alias unresolved: %q %v", root, e)
	}
}
func TestMyDriveRootRefusesMalformedOrTrashed(t *testing.T) {
	for _, reply := range []string{
		`{"id":"root","mimeType":"application/octet-stream"}`,
		`{"id":"my-root","mimeType":"application/vnd.google-apps.folder","trashed":true}`,
		`{"id":"../bad","mimeType":"application/vnd.google-apps.folder"}`,
		`{}`,
	} {
		t.Run(reply, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(reply))
			}))
			defer srv.Close()
			c := &Client{http: srv.Client(), base: srv.URL}
			if _, e := c.MyDriveRoot(context.Background()); e == nil {
				t.Fatal("invalid root accepted")
			}
		})
	}
}
