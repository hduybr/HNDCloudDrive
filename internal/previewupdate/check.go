// Package previewupdate checks only the HND Full Windows preview channel.
// No GitHub credentials, cloud configuration or local account data are used.
package previewupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	repo     = "hduybr/HNDCloudDrive"
	feed     = "https://api.github.com/repos/" + repo + "/releases?per_page=20"
	prefix   = "0.1.0-dev."
	maxSetup = 200 << 20
)

var errUpdate = errors.New("preview unavailable or invalid")

type asset struct {
	Name, Digest, State string
	Size                int64
}
type release struct {
	Tag    string `json:"tag_name"`
	Draft  bool
	Assets []asset
}
type Offer struct {
	Version     string
	setup, sums asset
}

func build(v string) int {
	s, ok := strings.CutPrefix(v, prefix)
	if !ok || len(s) == 0 || len(s) > 9 || s[0] == '0' {
		return 0
	}
	n, e := strconv.Atoi(s)
	if e != nil || n <= 0 || strconv.Itoa(n) != s {
		return 0
	}
	return n
}
func name(v string) string { return "HNDCloudDrive-Full-" + v + "-win-x64-Setup.exe" }
func (a asset) valid(limit int64) bool {
	raw, ok := strings.CutPrefix(a.Digest, "sha256:")
	if !ok || len(raw) != 64 || a.State != "uploaded" || a.Size < 1 || a.Size > limit {
		return false
	}
	_, err := hex.DecodeString(raw)
	return err == nil
}
func (o Offer) valid() bool {
	return build(o.Version) > 0 && o.setup.Name == name(o.Version) && o.setup.valid(maxSetup) && o.sums.Name == "SHA256SUMS.txt" && o.sums.valid(4096)
}
func choose(current string, releases []release) (Offer, error) {
	n := build(current)
	if n == 0 {
		return Offer{}, errUpdate
	}
	var best Offer
	for _, r := range releases {
		if r.Draft || !strings.HasPrefix(r.Tag, "v") {
			continue
		}
		v := r.Tag[1:]
		if build(v) <= n {
			continue
		}
		n = build(v)
		best = Offer{Version: v}
		for _, a := range r.Assets {
			switch a.Name {
			case name(v):
				best.setup = a
			case "SHA256SUMS.txt":
				best.sums = a
			}
		}
	}
	if best.Version != "" && !best.valid() {
		return Offer{}, errUpdate
	}
	return best, nil
}

func allowed(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" {
		return false
	}
	switch u.Host {
	case "api.github.com":
		return u.String() == feed
	case "github.com":
		return strings.HasPrefix(u.Path, "/"+repo+"/releases/download/") && !strings.Contains(u.Path, "..")
	case "release-assets.githubusercontent.com", "objects.githubusercontent.com":
		return true
	}
	return false
}
func client() *http.Client {
	return &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 4 || via[0].URL.Host == "api.github.com" || !allowed(req.URL) {
			return errUpdate
		}
		return nil
	}}
}
func fetch(ctx context.Context, c *http.Client, endpoint string) (io.ReadCloser, error) {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if e != nil || !allowed(req.URL) {
		return nil, errUpdate
	}
	req.Header.Set("User-Agent", "HNDCloudDrive-Full")
	res, e := c.Do(req)
	if e != nil {
		return nil, errUpdate
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, errUpdate
	}
	return res.Body, nil
}

func Check(ctx context.Context, current string) (Offer, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	body, err := fetch(ctx, client(), feed)
	if err != nil {
		return Offer{}, err
	}
	defer body.Close()
	b, err := io.ReadAll(io.LimitReader(body, (2<<20)+1))
	var items []release
	if err != nil || len(b) > 2<<20 || json.Unmarshal(b, &items) != nil || len(items) == 0 {
		return Offer{}, errUpdate
	}
	return choose(current, items)
}
func (o Offer) get(ctx context.Context, c *http.Client, a asset, dst io.Writer) error {
	body, e := fetch(ctx, c, "https://github.com/"+repo+"/releases/download/v"+o.Version+"/"+a.Name)
	if e != nil {
		return e
	}
	defer body.Close()
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(dst, h), io.LimitReader(body, a.Size+1))
	if e != nil || n != a.Size || "sha256:"+hex.EncodeToString(h.Sum(nil)) != a.Digest {
		return errUpdate
	}
	return nil
}
func (o Offer) download(ctx context.Context, c *http.Client, dst io.Writer) error {
	if !o.valid() {
		return errUpdate
	}
	var sums strings.Builder
	if o.get(ctx, c, o.sums, &sums) != nil {
		return errUpdate
	}
	fields := strings.Fields(sums.String())
	if len(fields) != 2 || fields[1] != o.setup.Name || "sha256:"+fields[0] != o.setup.Digest {
		return errUpdate
	}
	return o.get(ctx, c, o.setup, dst)
}
