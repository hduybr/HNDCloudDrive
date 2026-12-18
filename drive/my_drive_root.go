package drive

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
)

// MyDriveRoot resolves Google's literal "root" alias into the real Drive
// folder ID before building a namespace. The alias itself never appears in
// child metadata; comparing parent IDs to the string "root" is incorrect.
// This operation only reads metadata. It grants no mutation authority.
func (c *Client) MyDriveRoot(ctx context.Context) (string, error) {
	response, e := c.request(ctx, "/files/root", url.Values{
		"fields":            {"id,mimeType,trashed"},
		"supportsAllDrives": {"true"},
	})
	if e != nil {
		return "", e
	}
	defer response.Body.Close()
	var f File
	if e = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&f); e != nil {
		return "", errors.New("invalid My Drive root response")
	}
	if !validID(f.ID) || f.MimeType != FolderMime || f.Trashed {
		return "", errors.New("My Drive root is not an available Google folder")
	}
	return f.ID, nil
}
