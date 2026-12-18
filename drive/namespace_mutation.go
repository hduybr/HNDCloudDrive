package drive

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"hnd/clouddrive/journal"
)

// MutationScope deliberately starts with a newly generated fixture root.
// Only IDs issued by Reserve in this scope can be written. The dynamic
// catalog alone is not authorization to write arbitrary Drive IDs.
type MutationScope struct {
	client          *Client
	Root            File
	issued          map[string]bool
	personalAccount string          // non-empty only for verified real My Drive
	reserved        map[string]bool // durable generated IDs not yet visible in index

}
type NamespaceMutation struct {
	Kind, ID, Parent, Name string
	Directory              bool
	Before                 NamespaceNode
	SHA256                 string
	Size                   int64
}

func NewMutationScope(ctx context.Context, c *Client) (*MutationScope, error) {
	hc := *c.http
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c = &Client{http: &hc, base: c.base}
	var nonce [12]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return nil, e
	}
	root, e := c.newTestFolder(ctx, "HNDCloudDrive-dynamic-"+hex.EncodeToString(nonce[:]), "")
	if e != nil {
		return nil, e
	}
	return &MutationScope{client: c, Root: root, issued: map[string]bool{}}, nil
}
func (s *MutationScope) Reserve(ctx context.Context) (string, error) {
	r, e := s.client.request(ctx, "/files/generateIds", url.Values{"count": {"1"}, "space": {"drive"}, "type": {"files"}})
	if e != nil {
		return "", e
	}
	defer r.Body.Close()
	var ids struct {
		IDs []string `json:"ids"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&ids) != nil || len(ids.IDs) != 1 || !validID(ids.IDs[0]) || ids.IDs[0] == s.Root.ID || s.issued[ids.IDs[0]] {
		return "", errors.New("invalid generated mutation identity")
	}
	id := ids.IDs[0]
	s.issued[id] = true
	if s.personalAccount != "" {
		s.reserved[id] = true
	}

	return id, nil
}
func (s *MutationScope) verifyParent(ctx context.Context, parent string) error {
	seen := map[string]bool{}
	for parent != s.Root.ID {
		if !s.issued[parent] || seen[parent] || len(seen) > 128 {
			return errors.New("destination outside generated scope")
		}
		seen[parent] = true
		n, e := s.client.namespaceMetadata(ctx, parent)
		if e != nil {
			return e
		}
		if n.MimeType != FolderMime {
			return errors.New("mutation parent is not a directory")
		}
		parent = n.Parents[0]
	}
	root, e := s.client.Metadata(ctx, s.Root.ID)
	if e != nil {
		return e
	}
	if root.Trashed || root.Name != s.Root.Name || root.MimeType != FolderMime {
		return journal.ErrConflict
	}
	return nil
}
func (s *MutationScope) node(ctx context.Context, id string) (NamespaceNode, error) {
	if !s.issued[id] {
		return NamespaceNode{}, errors.New("outside generated mutation IDs")
	}
	f, e := s.client.namespaceMetadata(ctx, id)
	if e != nil {
		return NamespaceNode{}, e
	}
	if e = s.verifyParent(ctx, f.Parents[0]); e != nil {
		return NamespaceNode{}, e
	}
	return NamespaceNode{File: f.File, Parent: f.Parents[0], LocalName: f.Name}, nil
}
func mutationMatches(n NamespaceNode, m NamespaceMutation) bool {
	if n.File.ID != m.ID || n.Parent != m.Parent || n.File.Name != m.Name || n.File.Trashed {
		return false
	}
	if m.Directory {
		return n.File.MimeType == FolderMime
	}
	return n.File.MimeType != "application/vnd.google-apps.folder" && n.File.Size != nil && *n.File.Size == m.Size && strings.EqualFold(n.File.SHA256, m.SHA256)
}
func sameMutationBaseline(n, b NamespaceNode) bool {
	return n.File.ID == b.File.ID && n.Parent == b.Parent && n.File.Name == b.File.Name && sameContent(n.File, b.File) && !n.File.Trashed
}
func (s *MutationScope) Apply(ctx context.Context, m NamespaceMutation, data []byte) (NamespaceNode, error) {
	if !s.issued[m.ID] || !portableName(m.Name) || !validID(m.Parent) || m.ID == m.Parent {
		return NamespaceNode{}, errors.New("invalid mutation scope/target")
	}
	if m.Kind != "create" && m.Kind != "move" && m.Kind != "update" {
		return NamespaceNode{}, errors.New("unsupported mutation")
	}
	metadataMove := m.Kind == "move" && !m.Directory && data == nil
	if m.Directory {
		if m.Kind == "update" || len(data) != 0 || m.Size != 0 || m.SHA256 != "" {
			return NamespaceNode{}, errors.New("invalid directory mutation")
		}
	} else if metadataMove {
		if m.Before.File.Size == nil || *m.Before.File.Size != m.Size ||
			m.Before.File.SHA256 != m.SHA256 || m.Size < 0 || m.SHA256 == "" {
			return NamespaceNode{}, errors.New("unsafe metadata-only relocation")
		}
	} else if m.Size < 0 || m.Size > 5_000_000 || int64(len(data)) != m.Size || hashContent(string(data)) != m.SHA256 {
		return NamespaceNode{}, errors.New("invalid durable binary snapshot")
	}
	if e := s.verifyParent(ctx, m.Parent); e != nil {
		return NamespaceNode{}, e
	}
	if _, e := s.client.checkNamespaceDestination(ctx, m.Parent, m.Name, m.ID); e != nil {
		return NamespaceNode{}, e
	}
	if m.Kind == "create" {
		if m.Directory {
			// A crash after the server created this exact generated ID
			// but before C: acknowledgement must not POST it again.
			// Google can reject a reused generated ID with HTTP 400,
			// not just 409, even though the original folder is intact.
			if current, checkErr := s.node(ctx, m.ID); checkErr == nil {
				if mutationMatches(current, m) {
					return current, nil
				}
				return NamespaceNode{}, journal.ErrConflict
			}
		}
		if m.Directory {
			b, e := json.Marshal(map[string]any{"id": m.ID, "name": m.Name, "mimeType": FolderMime, "parents": []string{m.Parent}})
			if e != nil {
				return NamespaceNode{}, e
			}
			res, e := transferRequest(ctx, s.client.http, http.MethodPost, s.client.base+"/files?fields=id", b, map[string]string{"Content-Type": "application/json; charset=UTF-8"})
			if e != nil {
				return NamespaceNode{}, e
			}
			code := res.StatusCode
			res.Body.Close()
			if code != 200 && code != 201 && code != 409 {
				return NamespaceNode{}, statusError("scoped directory create", code)
			}
		} else {
			_, e := s.client.postNamespaceFile(ctx, namespaceIntent{ID: m.ID, Parent: m.Parent, Name: m.Name, SHA256: m.SHA256, Size: m.Size}, data)
			if e != nil {
				return NamespaceNode{}, e
			}
		}
	} else {
		if m.Before.File.ID != m.ID || m.Before.File.Trashed || (m.Before.File.MimeType == FolderMime) != m.Directory {
			return NamespaceNode{}, journal.ErrConflict
		}
		if m.Kind == "move" && !m.Directory && (m.Before.File.Size == nil || *m.Before.File.Size != m.Size || m.Before.File.SHA256 != m.SHA256) {
			return NamespaceNode{}, journal.ErrConflict
		}
		if m.Kind == "update" && (m.Before.Parent != m.Parent || m.Before.File.Name != m.Name) {
			return NamespaceNode{}, journal.ErrConflict
		}
		before, e := s.node(ctx, m.ID)
		if e != nil {
			return NamespaceNode{}, e
		}
		if mutationMatches(before, m) {
			return before, nil
		} // replay after remote acknowledgement
		if !sameMutationBaseline(before, m.Before) {
			return NamespaceNode{}, journal.ErrConflict
		}
		if m.Kind == "update" {
			// Reuse the proven small conditional content writer. The current
			// version and v2 ETag are checked atomically by the server.
			w := &IsolatedRemote{Client: s.client, id: m.ID, name: m.Name, v2: "https://www.googleapis.com/drive/v2", upload2: "https://www.googleapis.com/upload/drive/v2"}
			if _, e = w.Update(ctx, m.ID, before.File.Version, m.SHA256, m.Size, bytes.NewReader(data)); e != nil {
				return NamespaceNode{}, e
			}
		} else {
			v, e := s.client.namespaceV2Metadata(ctx, m.ID)
			if e != nil {
				return NamespaceNode{}, e
			}
			if (v.Version != before.File.Version && !metadataMove) || v.Title != before.File.Name || v.Parents[0].ID != before.Parent {
				return NamespaceNode{}, journal.ErrConflict
			}
			old := namespaceIntent{ID: m.ID, Parent: before.Parent, Name: before.File.Name, SHA256: m.SHA256, Size: m.Size}
			next := old
			next.Parent = m.Parent
			next.Name = m.Name
			code, e := s.client.patchNamespace(ctx, old, next, v.ETag)
			if e != nil {
				return NamespaceNode{}, e
			}
			if code == 412 || code == 409 {
				return NamespaceNode{}, journal.ErrConflict
			}
			if code != 200 {
				return NamespaceNode{}, statusError("scoped relocation", code)
			}
		}
	}
	after, e := s.node(ctx, m.ID)
	if e != nil {
		return NamespaceNode{}, e
	}
	if !mutationMatches(after, m) {
		return NamespaceNode{}, journal.ErrConflict
	}
	if n, e := s.client.checkNamespaceDestination(ctx, m.Parent, m.Name, m.ID); e != nil || n != 1 {
		return NamespaceNode{}, errors.Join(e, journal.ErrConflict)
	}
	return after, nil
}

// Trash is deliberately explicit, non-recursive and conditional. Missing
// local paths alone are not delete authorization. The caller must retain
// the exact acknowledged snapshot before calling. Permanent DELETE is
// never issued by this writer.
func (s *MutationScope) Trash(ctx context.Context, b NamespaceNode, data []byte) (File, error) {
	if !s.issued[b.File.ID] || b.File.MimeType == FolderMime || b.File.Size == nil || *b.File.Size != int64(len(data)) || b.File.SHA256 != hashContent(string(data)) {
		return File{}, errors.New("trash requires enrolled file and retained snapshot")
	}
	f, e := s.client.Metadata(ctx, b.File.ID)
	if e != nil {
		return File{}, e
	}
	if f.Trashed {
		if f.SHA256 == b.File.SHA256 {
			return f, nil
		}
		return File{}, journal.ErrConflict
	}
	before, e := s.node(ctx, b.File.ID)
	if e != nil {
		return File{}, e
	}
	if !sameMutationBaseline(before, b) {
		return File{}, journal.ErrConflict
	}
	v, e := s.client.namespaceV2Metadata(ctx, b.File.ID)
	if e != nil {
		return File{}, e
	}
	if v.Version != before.File.Version || v.Title != before.File.Name || v.Parents[0].ID != before.Parent {
		return File{}, journal.ErrConflict
	}
	q := url.Values{"fields": {namespaceV2Fields}, "updateViewedDate": {"false"}}
	res, e := transferRequest(ctx, s.client.http, http.MethodPatch, "https://www.googleapis.com/drive/v2/files/"+b.File.ID+"?"+q.Encode(), []byte(`{"labels":{"trashed":true}}`), map[string]string{"Content-Type": "application/json; charset=UTF-8", "If-Match": v.ETag})
	if e != nil {
		return File{}, e
	}
	code := res.StatusCode
	res.Body.Close()
	if code == 412 || code == 409 {
		return File{}, journal.ErrConflict
	}
	if code != 200 {
		return File{}, statusError("scoped reversible trash", code)
	}
	f, e = s.client.Metadata(ctx, b.File.ID)
	if e != nil {
		return f, e
	}
	if !f.Trashed || f.SHA256 != b.File.SHA256 {
		return f, errors.New("trash acknowledgement not verified")
	}
	return f, nil
}
