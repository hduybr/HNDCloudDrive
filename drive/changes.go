package drive

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
)

type Change struct {
	FileID  string `json:"fileId"`
	Removed bool   `json:"removed"`
	File    *File  `json:"file"`
}
type ChangePage struct {
	Changes []Change `json:"changes"`
	Next    string   `json:"nextPageToken"`
	Start   string   `json:"newStartPageToken"`
}

func (c *Client) StartToken(ctx context.Context) (string, error) {
	resp, e := c.request(ctx, "/changes/startPageToken", url.Values{"supportsAllDrives": {"true"}})
	if e != nil {
		return "", e
	}
	defer resp.Body.Close()
	var out struct {
		Token string `json:"startPageToken"`
	}
	if e = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); e != nil || out.Token == "" {
		return "", errors.New("invalid Drive start token")
	}
	return out.Token, nil
}

func (c *Client) Changes(ctx context.Context, token string) (ChangePage, error) {
	var out ChangePage
	if token == "" || len(token) > 8192 {
		return out, errors.New("invalid change token")
	}
	query := url.Values{"pageToken": {token}, "pageSize": {"1000"}, "spaces": {"drive"}, "includeRemoved": {"true"}, "restrictToMyDrive": {"true"}, "supportsAllDrives": {"true"}, "fields": {"nextPageToken,newStartPageToken,changes(fileId,removed,file(" + fields + "))"}}
	resp, e := c.request(ctx, "/changes", query)
	if e != nil {
		return out, e
	}
	defer resp.Body.Close()
	if e = json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&out); e != nil {
		return ChangePage{}, errors.New("invalid Drive changes response")
	}
	if (out.Next == "") == (out.Start == "") {
		return ChangePage{}, errors.New("invalid change continuation")
	}
	if out.Next == token {
		return ChangePage{}, errors.New("repeated change page")
	}
	for _, ch := range out.Changes {
		if !validID(ch.FileID) || (!ch.Removed && (ch.File == nil || ch.File.ID != ch.FileID || ch.File.Version == "")) {
			return ChangePage{}, errors.New("invalid changed file identity")
		}
	}
	return out, nil
}
