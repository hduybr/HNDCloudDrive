package previewupdate

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const payload = "HND synthetic update verification fixture"

type fakeHTTP func(*http.Request) (*http.Response, error)

func (f fakeHTTP) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func testAsset(n, s string) asset {
	return asset{Name: n, State: "uploaded", Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(s))), Size: int64(len(s))}
}
func fixture(v string) (Offer, string) {
	a := testAsset(name(v), payload)
	sums := strings.TrimPrefix(a.Digest, "sha256:") + "  " + a.Name + "\r\n"
	return Offer{v, a, testAsset("SHA256SUMS.txt", sums)}, sums
}
func fakeClient(t *testing.T, o Offer, sums, body string) *http.Client {
	c := client()
	c.Transport = fakeHTTP(func(req *http.Request) (*http.Response, error) {
		base := "https://github.com/" + repo + "/releases/download/v" + o.Version + "/"
		if req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" || req.Method != "GET" {
			t.Error("unexpected credentials or method")
		}
		var data string
		switch req.URL.String() {
		case base + o.sums.Name:
			data = sums
		case base + o.setup.Name:
			data = body
		default:
			t.Fatal("unexpected destination")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})
	return c
}
func TestPreviewChannel(t *testing.T) {
	for _, v := range []string{"", "x", "0.1.0-dev.001", "0.1.0-dev.+9", "0.1.0-dev.1/abc", "0.1.0-dev.999999999999", "0.1.0-dev.0", "0.1.0-dev.7.exe", "0.1.0-dev.92-beta", "0.1.0", "v0.1.0-dev.95"} {
		if build(v) != 0 {
			t.Error("accepted", v)
		}
	}
	rel := func(n int) release {
		o, _ := fixture(fmt.Sprintf("0.1.0-dev.%d", n))
		return release{"v" + o.Version, false, []asset{o.sums, o.setup}}
	}
	draft := rel(110)
	draft.Draft = true
	releases := []release{rel(98), draft, rel(101), rel(100)}
	for _, row := range []struct{ cur, want string }{{"0.1.0-dev.99", "0.1.0-dev.101"}, {"0.1.0-dev.101", ""}, {"0.1.0-dev.103", ""}} {
		o, e := choose(row.cur, releases)
		if e != nil || o.Version != row.want {
			t.Fatal("wrong preview")
		}
	}
	if _, e := choose("other", releases); e == nil {
		t.Error("accepted unknown current build")
	}
	for _, bad := range []asset{{Name: "setup.exe"}, {Name: name("0.1.0-dev.101"), State: "uploaded", Size: 10, Digest: "sha256:broken"}} {
		r := rel(101)
		r.Assets[1] = bad
		if _, e := choose("0.1.0-dev.96", []release{r}); e == nil {
			t.Error("bad assets offered")
		}
	}
}
func TestUpdateHosts(t *testing.T) {
	for _, s := range []string{"http://github.com/" + repo + "/releases/download/test", "https://github.com.evil.test/x", "https://github.com/elsewhere/repo", "https://github.com@objects.githubusercontent.com/x", "https://release-assets.githubusercontent.com:444/x", "https://example.org/", "file:///test"} {
		u, e := url.Parse(s)
		if e != nil || allowed(u) {
			t.Error("invalid target", s)
		}
	}
	a, _ := http.NewRequest("GET", feed, nil)
	b, _ := http.NewRequest("GET", "https://release-assets.githubusercontent.com/path", nil)
	if !allowed(b.URL) || client().CheckRedirect(b, []*http.Request{a}) == nil {
		t.Fatal("API redirect")
	}
}
func TestUpdateDigests(t *testing.T) {
	o, s := fixture("0.1.0-dev.99")
	for _, row := range []struct {
		sums, data string
		ok         bool
	}{
		{s, payload, true}, {s, payload + "!", false}, {s, payload[1:], false}, {s, "X" + payload[1:], false}, {"x" + s[1:], payload, false},
	} {
		var b strings.Builder
		e := o.download(context.Background(), fakeClient(t, o, row.sums, row.data), &b)
		if (e == nil) != row.ok {
			t.Fatalf("unexpected verification result %v", e)
		}
	}
	for _, wrong := range []string{strings.Replace(s, "Full", "Fake", 1), s + s, "wrong", strings.Repeat("a", 64) + "  " + o.setup.Name} {
		bad := o
		bad.sums = testAsset(o.sums.Name, wrong)
		var b strings.Builder
		if bad.download(context.Background(), fakeClient(t, bad, wrong, payload), &b) == nil || b.Len() != 0 {
			t.Error("unbound sums")
		}
	}
}
