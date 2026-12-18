//go:build windows

package drive

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type NamespaceIndexLiveReport struct {
	CloudFolder, LocalFixture                                                                              string
	InitialNodes, ArrivalNodes, FinalNodes, RetainedDepartures, RootListCalls, SubtreeListCalls, FeedCalls int
	Created, Entered, Renamed, Departed, Reopened, NoFullRescan, SameChildID, SnapshotRetained             bool
	BootstrapMillis, ArrivalMillis                                                                         int64
}
type countedNamespace struct {
	*Client
	lists map[string]int
	feeds int
}

func (s *countedNamespace) NamespaceChildren(ctx context.Context, id, page string) ([]NamespaceNode, string, error) {
	s.lists[id]++
	return s.Client.NamespaceChildren(ctx, id, page)
}
func (s *countedNamespace) NamespaceChanges(ctx context.Context, t string) (NamespacePage, error) {
	s.feeds++
	return s.Client.NamespaceChanges(ctx, t)
}

// This live harness creates a new container and moves only its generated
// folder. The indexed workspace is one child of that container. A sibling
// subtree enters and leaves without deleting or altering any user files.
func (c *Client) CheckNamespaceIndexLive(ctx context.Context) (NamespaceIndexLiveReport, error) {
	return c.CheckNamespaceIndexObserved(ctx, nil)
}

// Observer is a local-only integration test hook, invoked at confirmed
// catalog checkpoints. It is never given authority to mutate cloud files.
func (c *Client) CheckNamespaceIndexObserved(ctx context.Context, observe func(string, string, string, NamespaceIndex) error) (out NamespaceIndexLiveReport, err error) {
	hc := *c.http
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c = &Client{http: &hc, base: c.base}
	account, err := c.AccountID(ctx)
	if err != nil {
		return
	}
	var nonce [12]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return
	}
	container, err := c.newTestFolder(ctx, "HNDCloudDrive-index-"+hex.EncodeToString(nonce[:]), "")
	if err != nil {
		return
	}
	out.CloudFolder = container.Name
	workspace, err := c.newTestFolder(ctx, "Workspace", container.ID)
	if err != nil {
		return
	}
	outside, err := c.newTestFolder(ctx, "Incoming", container.ID)
	if err != nil {
		return
	}
	nested, err := c.newTestFolder(ctx, "Nested", outside.ID)
	if err != nil {
		return
	}
	r, err := c.request(ctx, "/files/generateIds", url.Values{"count": {"1"}, "space": {"drive"}, "type": {"files"}})
	if err != nil {
		return
	}
	var ids struct {
		IDs []string `json:"ids"`
	}
	err = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&ids)
	r.Body.Close()
	if err != nil || len(ids.IDs) != 1 || !validID(ids.IDs[0]) {
		return out, errors.New("fixture ID missing")
	}
	data := []byte("HND recursive namespace retained snapshot\n")
	intent := namespaceIntent{ID: ids.IDs[0], Parent: nested.ID, Name: "Child.txt", SHA256: hashContent(string(data)), Size: int64(len(data))}
	status, err := c.postNamespaceFile(ctx, intent, data)
	if err != nil || status != 200 && status != 201 {
		return out, errors.New("fixture creation not verified")
	}
	if _, err = c.confirmNamespace(ctx, intent); err != nil {
		return
	}
	out.Created = true
	dir, err := os.MkdirTemp("", "hnd-namespace-index-")
	if err != nil {
		return
	}
	out.LocalFixture = dir
	path := filepath.Join(dir, "namespace.json")
	limits := DefaultNamespaceLimits()
	source := &countedNamespace{Client: c, lists: map[string]int{}}
	start := time.Now()
	index, err := BootstrapNamespace(ctx, source, workspace.ID, limits)
	if err != nil {
		return
	}
	out.BootstrapMillis = time.Since(start).Milliseconds()
	out.InitialNodes = len(index.Nodes)
	if out.InitialNodes != 0 {
		return out, errors.New("unexpected nonempty fixture workspace")
	}
	if err = SaveNamespaceIndex(path, account, index, limits); err != nil {
		return
	}
	index, err = LoadNamespaceIndex(path, account, workspace.ID, limits)
	if err != nil {
		return
	}
	out.Reopened = true
	if observe != nil {
		if err = observe("init", dir, account, index); err != nil {
			return
		}
	}
	// Only the just-created outside folder can be changed. Compare its
	// current parent and title, then use the exact v2 ETag for the PATCH.
	relocate := func(oldParent, oldName, nextParent, nextName string) error {
		old := namespaceIntent{ID: outside.ID, Parent: oldParent, Name: oldName}
		next := namespaceIntent{ID: outside.ID, Parent: nextParent, Name: nextName}
		if nextParent != workspace.ID && nextParent != container.ID {
			return errors.New("outside test container")
		}
		if _, e := c.checkNamespaceDestination(ctx, nextParent, nextName, outside.ID); e != nil {
			return e
		}
		for attempt := 0; attempt < 4; attempt++ {
			before, e := c.namespaceMetadata(ctx, outside.ID)
			if e != nil {
				return e
			}
			if before.Name != oldName || before.Parents[0] != oldParent || before.MimeType != FolderMime {
				return errors.New("folder baseline changed")
			}
			v, e := c.namespaceV2Metadata(ctx, outside.ID)
			if e != nil {
				return e
			}
			if v.Title != oldName || v.Parents[0].ID != oldParent {
				return errors.New("folder metadata changed")
			}
			if v.Version != before.Version {
				continue
			}
			code, e := c.patchNamespace(ctx, old, next, v.ETag)
			if e != nil {
				return e
			}
			if code == 412 {
				continue
			}
			if code != 200 {
				return statusError("fixture folder relocation", code)
			}
			after, e := c.namespaceMetadata(ctx, outside.ID)
			if e != nil {
				return e
			}
			if after.Name != nextName || after.Parents[0] != nextParent || after.MimeType != FolderMime {
				return errors.New("folder relocation not confirmed")
			}
			return nil
		}
		return errors.New("fixture folder ETag changed repeatedly")
	}
	poll := func(ready func(NamespaceIndex) bool) error {
		deadline := time.Now().Add(30 * time.Second)
		for {
			next, _, e := PollNamespace(ctx, source, index, limits)
			if e != nil {
				return e
			}
			if e = SaveNamespaceIndex(path, account, next, limits); e != nil {
				return e
			}
			index, e = LoadNamespaceIndex(path, account, workspace.ID, limits)
			if e != nil {
				return e
			}
			if ready(index) {
				return nil
			}
			if time.Now().After(deadline) {
				return errors.New("namespace change visibility timeout")
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(400 * time.Millisecond):
			}
		}
	}
	if err = relocate(container.ID, "Incoming", workspace.ID, "Incoming"); err != nil {
		return
	}
	start = time.Now()
	if err = poll(func(i NamespaceIndex) bool {
		return len(i.Nodes) == 3 && i.Nodes[intent.ID].File.SHA256 == intent.SHA256
	}); err != nil {
		return
	}
	out.ArrivalMillis = time.Since(start).Milliseconds()
	out.ArrivalNodes = len(index.Nodes)
	out.Entered = true
	if observe != nil {
		if err = observe("entered", dir, account, index); err != nil {
			return
		}
	}
	child, err := index.RelativePath(intent.ID)
	if err != nil || strings.Join(child, "/") != "Incoming/Nested/Child.txt" {
		return out, errors.New("incoming subtree path incorrect")
	}
	// Keep an immutable payload locally before recording departure.
	cache, err := OpenManagedCache(filepath.Join(dir, "snapshots"), 8<<20, 2)
	if err != nil {
		return
	}
	f, err := cache.Open(ctx, index.Nodes[intent.ID].File, c)
	if err != nil {
		return
	}
	f.Close()
	scans := source.lists[outside.ID] + source.lists[nested.ID]
	if err = relocate(workspace.ID, "Incoming", workspace.ID, "Đã đổi tên"); err != nil {
		return
	}
	if err = poll(func(i NamespaceIndex) bool { return i.Nodes[outside.ID].File.Name == "Đã đổi tên" }); err != nil {
		return
	}
	child, err = index.RelativePath(intent.ID)
	if err != nil || strings.Join(child, "/") != "Đã đổi tên/Nested/Child.txt" || index.Nodes[intent.ID].File.ID != intent.ID {
		return out, errors.New("rename did not retain descendant identity")
	}
	if source.lists[outside.ID]+source.lists[nested.ID] != scans {
		return out, errors.New("rename caused unnecessary subtree listing")
	}
	out.Renamed = true
	out.SameChildID = true
	if observe != nil {
		if err = observe("renamed", dir, account, index); err != nil {
			return
		}
	}
	if err = relocate(workspace.ID, "Đã đổi tên", container.ID, "Đã đổi tên"); err != nil {
		return
	}
	if err = poll(func(i NamespaceIndex) bool { return len(i.Nodes) == 0 && len(i.Departed) == 3 }); err != nil {
		return
	}
	out.Departed = true
	out.FinalNodes = len(index.Nodes)
	out.RetainedDepartures = len(index.Departed)
	if observe != nil {
		if err = observe("departed", dir, account, index); err != nil {
			return
		}
	}
	f, err = cache.Open(ctx, index.Departed[intent.ID].File, nil)
	if err != nil {
		return
	}
	b, err := io.ReadAll(f)
	f.Close()
	if err != nil || string(b) != string(data) {
		return out, errors.New("departed child cache lost")
	}
	out.SnapshotRetained = true
	out.RootListCalls = source.lists[workspace.ID]
	out.SubtreeListCalls = source.lists[outside.ID] + source.lists[nested.ID]
	out.FeedCalls = source.feeds
	out.NoFullRescan = out.RootListCalls == 1 && out.SubtreeListCalls == 2
	if !out.NoFullRescan {
		return out, errors.New("unexpected listing counts")
	}
	return out, nil
}
