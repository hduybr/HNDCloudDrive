package drive

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
)

func (c *Client) NamespaceChildren(ctx context.Context, parent, page string) ([]NamespaceNode, string, error) {
	if !validID(parent) || len(page) > 8192 {
		return nil, "", errors.New("invalid namespace folder/page")
	}
	q := url.Values{"q": {"'" + parent + "' in parents and trashed = false"}, "fields": {"nextPageToken,incompleteSearch,files(" + namespaceFields + ")"}, "pageSize": {"1000"}, "supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"}}
	if page != "" {
		q.Set("pageToken", page)
	}
	resp, e := c.request(ctx, "/files", q)
	if e != nil {
		return nil, "", e
	}
	defer resp.Body.Close()
	var data struct {
		Files      []namespaceMeta
		Next       string `json:"nextPageToken"`
		Incomplete bool   `json:"incompleteSearch"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&data) != nil || data.Incomplete {
		return nil, "", errors.New("incomplete namespace list response")
	}
	out := make([]NamespaceNode, 0, len(data.Files))
	for _, v := range data.Files {
		if len(v.Parents) != 1 || v.Parents[0] != parent {
			return nil, "", errors.New("namespace parent changed during listing")
		}
		n := NamespaceNode{File: v.File, Parent: parent}
		if !validNamespaceNode(n) {
			return nil, "", errors.New("invalid namespace file")
		}
		out = append(out, n)
	}
	return out, data.Next, nil
}
func (c *Client) NamespaceChanges(ctx context.Context, token string) (NamespacePage, error) {
	var out NamespacePage
	if token == "" || len(token) > 8192 {
		return out, errors.New("invalid namespace token")
	}
	q := url.Values{"pageToken": {token}, "pageSize": {"1000"}, "spaces": {"drive"}, "includeRemoved": {"true"}, "restrictToMyDrive": {"true"}, "supportsAllDrives": {"true"}, "fields": {"nextPageToken,newStartPageToken,changes(fileId,removed,file(" + namespaceFields + "))"}}
	resp, e := c.request(ctx, "/changes", q)
	if e != nil {
		return out, e
	}
	defer resp.Body.Close()
	var data struct {
		Changes []struct {
			ID      string `json:"fileId"`
			Removed bool
			File    *namespaceMeta
		}
		Next  string `json:"nextPageToken"`
		Start string `json:"newStartPageToken"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&data) != nil || (data.Next == "") == (data.Start == "") {
		return out, errors.New("invalid namespace feed response")
	}
	out.Next = data.Next
	out.Start = data.Start
	for _, v := range data.Changes {
		if !validID(v.ID) || (!v.Removed && (v.File == nil || v.File.ID != v.ID)) {
			return NamespacePage{}, errors.New("invalid namespace feed identity")
		}
		event := NamespaceEvent{ID: v.ID, Removed: v.Removed}
		if !v.Removed {
			if len(v.File.Parents) > 1 {
				return NamespacePage{}, errors.New("ambiguous namespace parent")
			}
			node := NamespaceNode{File: v.File.File}
			if len(v.File.Parents) == 1 {
				node.Parent = v.File.Parents[0]
			}
			event.Node = &node
		}
		out.Events = append(out.Events, event)
	}
	return out, nil
}
