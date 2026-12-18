package drive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestLiveProbeOnlyTouchesGeneratedFile(t *testing.T) {
	for _, mode := range []string{"protected", "ignores-precondition", "missing-etag"} {
		t.Run(mode, func(t *testing.T) {
			var mu sync.Mutex
			var name, content string
			version := 1
			writes := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				meta := func() File { f := fixture(content, fmt.Sprint(version)); f.Name = name; return f }
				tag := func() string { return fmt.Sprintf("\"v%d\"", version) }
				switch {
				case r.Method == "GET" && r.URL.Path == "/files/generateIds":
					fmt.Fprint(w, `{"ids":["file_A"]}`)
				case r.Method == "POST" && r.URL.Path == "/files":
					typ, p, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
					if e != nil || typ != "multipart/related" {
						t.Error("multipart required")
						w.WriteHeader(400)
						return
					}
					m := multipart.NewReader(r.Body, p["boundary"])
					part, e := m.NextPart()
					if e != nil {
						t.Error(e)
						w.WriteHeader(400)
						return
					}
					var props map[string]string
					if e = json.NewDecoder(part).Decode(&props); e != nil || props["id"] != "file_A" || !strings.HasPrefix(props["name"], "HNDCloudDrive-test-") {
						t.Error("unsafe fixture identity")
						w.WriteHeader(400)
						return
					}
					name = props["name"]
					part, e = m.NextPart()
					if e != nil {
						t.Error(e)
						w.WriteHeader(400)
						return
					}
					b, e := io.ReadAll(part)
					if e != nil {
						t.Error(e)
						w.WriteHeader(400)
						return
					}
					content = string(b)
					json.NewEncoder(w).Encode(meta())
				case r.Method == "GET" && r.URL.Path == "/files/file_A":
					if r.URL.Query().Get("alt") == "media" {
						fmt.Fprint(w, content)
						return
					}
					if mode != "missing-etag" {
						w.Header().Set("ETag", tag())
					}
					json.NewEncoder(w).Encode(meta())
				case r.Method == "PATCH" && r.URL.Path == "/files/file_A":
					writes++
					if mode != "ignores-precondition" && r.Header.Get("If-Match") != tag() {
						w.WriteHeader(412)
						return
					}
					b, e := io.ReadAll(r.Body)
					if e != nil {
						t.Error(e)
						w.WriteHeader(400)
						return
					}
					content = string(b)
					version++
					json.NewEncoder(w).Encode(meta())
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(400)
				}
			}))
			defer server.Close()
			c := &Client{http: server.Client(), base: server.URL}
			report, err := c.liveCheck(context.Background(), server.URL)
			mu.Lock()
			n := writes
			mu.Unlock()
			if !report.Read || report.Name == "" {
				t.Fatal("read/create not verified", report, err)
			}
			switch mode {
			case "protected":
				if err != nil || !report.Update || !report.StaleRejected || n != 2 {
					t.Fatal("valid conditional check failed", report, n, err)
				}
			case "ignores-precondition":
				if err == nil || report.StaleRejected || n != 2 {
					t.Fatal("unsafe server passed", report, n, err)
				}
			case "missing-etag":
				if !errors.Is(err, ErrConditionalUnverified) || n != 0 {
					t.Fatal("write without ETag", report, n, err)
				}
			}
		})
	}
}
