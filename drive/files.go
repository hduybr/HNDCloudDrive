package drive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const baseURL = "https://www.googleapis.com/drive/v3"

var ErrUnsupported = errors.New("not a downloadable binary file")
var ErrRemoteChanged = errors.New("remote file content changed")

type File struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	MimeType     string `json:"mimeType"`
	Version      string `json:"version"`
	Revision     string `json:"headRevisionId"`
	Size         *int64 `json:"size,string"`
	MD5          string `json:"md5Checksum"`
	SHA256       string `json:"sha256Checksum"`
	Trashed      bool   `json:"trashed"`
	Capabilities struct {
		CanDownload bool `json:"canDownload"`
	} `json:"capabilities"`
}

const fields = "id,name,mimeType,version,headRevisionId,size,md5Checksum,sha256Checksum,trashed,capabilities(canDownload)"

type Client struct {
	http *http.Client
	base string
}

func New(client *http.Client) *Client { return &Client{http: client, base: baseURL} }

func (c *Client) AccountID(ctx context.Context) (string, error) {
	resp, e := c.request(ctx, "/about", url.Values{"fields": {"user(permissionId)"}})
	if e != nil {
		return "", e
	}
	defer resp.Body.Close()
	var result struct {
		User struct {
			PermissionID string `json:"permissionId"`
		} `json:"user"`
	}
	if e = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); e != nil || result.User.PermissionID == "" {
		return "", errors.New("Drive account identity unavailable")
	}
	return result.User.PermissionID, nil
}

func (c *Client) request(ctx context.Context, endpoint string, query url.Values) (*http.Response, error) {
	u := c.base + endpoint + "?" + query.Encode()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if e != nil {
		return nil, errors.New("invalid Drive request")
	}
	resp, e := c.http.Do(req)
	if e != nil {
		return nil, fmt.Errorf("Drive connection failed: %w", ctxErr(ctx))
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, &HTTPStatusError{Status: resp.StatusCode, Detail: fmt.Sprintf("Drive request failed (HTTP %d)", resp.StatusCode)}
	}
	return resp, nil
}

func ctxErr(ctx context.Context) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	return errors.New("network unavailable")
}

func validID(id string) bool {
	if id == "" || len(id) > 512 {
		return false
	}
	for _, r := range id {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func (c *Client) Metadata(ctx context.Context, id string) (File, error) {
	var f File
	if !validID(id) {
		return f, errors.New("invalid Drive file ID")
	}
	resp, e := c.request(ctx, "/files/"+id, url.Values{"fields": {fields}, "supportsAllDrives": {"true"}})
	if e != nil {
		return f, e
	}
	defer resp.Body.Close()
	if e = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&f); e != nil {
		return File{}, errors.New("invalid Drive metadata")
	}
	if f.ID != id || f.Version == "" {
		return File{}, errors.New("Drive metadata identity mismatch")
	}
	return f, nil
}

// List returns one page of children. Never merge duplicate names: the
// stable file ID is the identity. Native Docs are listed but not hydrated.
func (c *Client) List(ctx context.Context, parent, page string) ([]File, string, error) {
	if !validID(parent) {
		return nil, "", errors.New("invalid Drive folder ID")
	}
	q := url.Values{"q": {"'" + parent + "' in parents and trashed = false"}, "fields": {"nextPageToken,incompleteSearch,files(" + fields + ")"}, "pageSize": {"1000"}, "supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"}}
	if page != "" {
		q.Set("pageToken", page)
	}
	resp, e := c.request(ctx, "/files", q)
	if e != nil {
		return nil, "", e
	}
	defer resp.Body.Close()
	var out struct {
		Files      []File `json:"files"`
		Next       string `json:"nextPageToken"`
		Incomplete bool   `json:"incompleteSearch"`
	}
	if e = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&out); e != nil {
		return nil, "", errors.New("invalid Drive list response")
	}
	if out.Incomplete {
		return nil, "", errors.New("Drive returned incomplete listing")
	}
	for _, f := range out.Files {
		if !validID(f.ID) || f.Version == "" {
			return nil, "", errors.New("invalid Drive child metadata")
		}
	}
	return out.Files, out.Next, nil
}

func (c *Client) Download(ctx context.Context, f File) (io.ReadCloser, error) {
	if !validID(f.ID) || f.Trashed || !f.Capabilities.CanDownload || f.Size == nil || *f.Size < 0 || strings.HasPrefix(f.MimeType, "application/vnd.google-apps.") {
		return nil, ErrUnsupported
	}
	resp, e := c.request(ctx, "/files/"+f.ID, url.Values{"alt": {"media"}, "supportsAllDrives": {"true"}})
	if e != nil {
		return nil, e
	}
	return resp.Body, nil
}
