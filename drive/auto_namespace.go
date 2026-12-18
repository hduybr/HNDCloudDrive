package drive

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"hnd/clouddrive/journal"
)

// AutoNamespace is deliberately scoped to a fresh synthetic two-directory
// workspace. All mutations address only generated IDs and owned folders.
type AutoNamespace struct {
	client    *Client
	Root, Sub File
	reserved  NamespaceCreation
	current   namespaceIntent
	md5       string
}

func NewAutoNamespace(ctx context.Context, c *Client) (*AutoNamespace, error) {
	hc := *c.http
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c = &Client{http: &hc, base: c.base}
	var nonce [12]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return nil, e
	}
	root, e := c.newTestFolder(ctx, "HNDCloudDrive-auto-"+hex.EncodeToString(nonce[:]), "")
	if e != nil {
		return nil, e
	}
	sub, e := c.newTestFolder(ctx, "Nested", root.ID)
	if e != nil {
		return nil, e
	}
	if root.ID == sub.ID {
		return nil, errors.New("invalid test folders")
	}
	return &AutoNamespace{client: c, Root: root, Sub: sub}, nil
}
func (s *AutoNamespace) folder(nested bool) string {
	if nested {
		return s.Sub.ID
	}
	return s.Root.ID
}

type NamespaceCreation struct {
	ID, Name, SHA256 string
	Nested           bool
	Size             int64
}

func (s *AutoNamespace) Reserve(ctx context.Context, name string, nested bool, data []byte) (NamespaceCreation, error) {
	if s.current.ID != "" || !portableName(name) || len(data) > 5_000_000 {
		return NamespaceCreation{}, errors.New("outside create fixture policy")
	}
	res, e := s.client.request(ctx, "/files/generateIds", url.Values{"count": {"1"}, "space": {"drive"}, "type": {"files"}})
	if e != nil {
		return NamespaceCreation{}, e
	}
	defer res.Body.Close()
	var ids struct {
		IDs []string `json:"ids"`
	}
	if json.NewDecoder(res.Body).Decode(&ids) != nil || len(ids.IDs) != 1 || !validID(ids.IDs[0]) || ids.IDs[0] == s.Root.ID || ids.IDs[0] == s.Sub.ID {
		return NamespaceCreation{}, errors.New("invalid reserved ID")
	}
	s.reserved = NamespaceCreation{ID: ids.IDs[0], Name: name, Nested: nested, SHA256: hashContent(string(data)), Size: int64(len(data))}
	return s.reserved, nil
}

// Commit takes an intent reserved for this fresh workspace. The coordinator
// must durably record the generated ID before first POST. A 409 is accepted
// only if identity, parent, name and full content hash all match.
func (s *AutoNamespace) Commit(ctx context.Context, i NamespaceCreation, data []byte) (File, error) {
	if i != s.reserved || i.ID == "" {
		return File{}, errors.New("unreserved fixture ID")
	}
	if s.current.ID != "" && s.current.ID != i.ID {
		return File{}, errors.New("only one file per preview scope")
	}
	n := namespaceIntent{ID: i.ID, Name: i.Name, Parent: s.folder(i.Nested), SHA256: i.SHA256, Size: i.Size}
	if _, e := s.client.checkNamespaceDestination(ctx, n.Parent, n.Name, n.ID); e != nil {
		return File{}, e
	}
	code, e := s.client.postNamespaceFile(ctx, n, data)
	if e != nil {
		return File{}, e
	}
	if code != 200 && code != 201 && code != 409 {
		return File{}, errors.New("create not acknowledged")
	}
	f, e := s.client.confirmNamespace(ctx, n)
	if e != nil {
		return File{}, e
	}
	h := md5.Sum(data)
	s.current = n
	s.md5 = hex.EncodeToString(h[:])
	return f.File, nil
}
func (s *AutoNamespace) Relocate(ctx context.Context, name string, nested bool, sha string) (File, error) {
	if s.current.ID == "" || !portableName(name) || !strings.EqualFold(s.current.SHA256, sha) {
		return File{}, journal.ErrConflict
	}
	next := s.current
	next.Name = name
	next.Parent = s.folder(nested)
	// Reconcile a successful prior request whose response was lost.
	f, e := s.client.namespaceMetadata(ctx, next.ID)
	if e != nil {
		return File{}, e
	}
	if !matchesNamespace(f, next) {
		if !matchesNamespace(f, s.current) {
			return File{}, journal.ErrConflict
		}
		if _, _, e = s.client.moveFixture(ctx, s.current, next, s.md5); e != nil {
			return File{}, e
		}
		f, e = s.client.confirmNamespace(ctx, next)
		if e != nil {
			return File{}, e
		}
	}
	s.current = next
	return f.File, nil
}
func (s *AutoNamespace) Confirm(ctx context.Context, name string, nested bool, sha string) (File, error) {
	if s.current.ID == "" || s.current.Name != name || s.current.Parent != s.folder(nested) || s.current.SHA256 != sha {
		return File{}, journal.ErrConflict
	}
	f, e := s.client.confirmNamespace(ctx, s.current)
	return f.File, e
}
