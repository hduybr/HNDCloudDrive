package drive

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"hnd/clouddrive/journal"
)

// PersistedFixture is restored only from the DPAPI-sealed manifest created by
// the fresh synthetic initializer. There is no CLI for enrolling user IDs.
type PersistedFixture struct {
	Folder File
	Plan   TreePlan
}
type FixtureRemote struct {
	*MultiFixture
	root    File
	parents map[string]string
	sub     File
}

// RestoreFixture requires trusted, account-bound fixture enrollment. The
// worker checks the folder and parent chain before enabling cloud access.
func RestoreFixture(c *Client, m PersistedFixture) (*FixtureRemote, error) {
	if c == nil || !validID(m.Folder.ID) || m.Folder.MimeType != FolderMime || !strings.HasPrefix(m.Folder.Name, "HNDCloudDrive-tree-") || len(m.Folder.Name) != len("HNDCloudDrive-tree-")+24 || len(m.Plan.Entries) != 5 || m.Plan.Unsupported != 0 {
		return nil, errors.New("invalid persisted fixture scope")
	}
	hc := *c.http
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c = &Client{http: &hc, base: c.base}
	r := &FixtureRemote{MultiFixture: &MultiFixture{client: c, files: map[string]*IsolatedRemote{}}, root: m.Folder, parents: map[string]string{}}
	seen := map[string]bool{m.Folder.ID: true}
	for _, v := range m.Plan.Entries {
		if !validID(v.File.ID) || seen[v.File.ID] || len(v.Path) == 0 || len(v.Path) > 2 {
			return nil, errors.New("invalid fixture member")
		}
		seen[v.File.ID] = true
		if v.Directory {
			if r.sub.ID != "" || len(v.Path) != 1 || v.File.MimeType != FolderMime || v.File.Name != "Tài liệu" {
				return nil, errors.New("invalid fixture directory")
			}
			r.sub = v.File
		} else {
			if _, e := key(v.File); e != nil {
				return nil, e
			}
			r.files[v.File.ID] = &IsolatedRemote{Client: c, id: v.File.ID, name: v.File.Name, v2: "https://www.googleapis.com/drive/v2", upload2: "https://www.googleapis.com/upload/drive/v2"}
			parent := m.Folder.ID
			if len(v.Path) == 2 {
				if r.sub.ID == "" || v.Path[0] != r.sub.Name {
					return nil, errors.New("unknown fixture parent")
				}
				parent = r.sub.ID
			}
			r.parents[v.File.ID] = parent
		}
	}
	if len(r.files) != 4 || r.sub.ID == "" {
		return nil, errors.New("incomplete fixture scope")
	}
	return r, nil
}
func (r *FixtureRemote) VerifyRoot(ctx context.Context) error {
	f, e := r.client.Metadata(ctx, r.root.ID)
	if e != nil {
		return e
	}
	if f.Name != r.root.Name || f.MimeType != FolderMime || f.Trashed {
		return journal.ErrConflict
	}
	sub, e := r.client.namespaceMetadata(ctx, r.sub.ID)
	if e != nil {
		return e
	}
	if sub.Name != r.sub.Name || sub.MimeType != FolderMime || sub.Parents[0] != r.root.ID {
		return journal.ErrConflict
	}
	return nil
}
func (r *FixtureRemote) Metadata(ctx context.Context, id string) (File, error) {
	member, ok := r.files[id]
	if !ok {
		return File{}, errors.New("outside persistent fixture")
	}
	f, e := r.client.namespaceMetadata(ctx, id)
	if e != nil {
		return File{}, e
	}
	if f.Name != member.name || f.Parents[0] != r.parents[id] {
		return File{}, journal.ErrConflict
	}
	return f.File, nil
}
func (r *FixtureRemote) Update(ctx context.Context, id, base, digest string, size int64, body io.Reader) (File, error) {
	f, e := r.Metadata(ctx, id)
	if e != nil {
		return File{}, e
	}
	// The member's conditional writer independently checks this exact version
	// and ETag, so a move after the parent check cannot bypass the CAS.
	if f.Version != base && f.SHA256 != digest {
		return File{}, journal.ErrConflict
	}
	return r.MultiFixture.Update(ctx, id, base, digest, size, body)
}
