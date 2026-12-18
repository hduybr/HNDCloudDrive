//go:build windows && amd64

package wincloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"hnd/clouddrive/journal"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/drive"
)

// One sealed session per queue record. Persist it before sending any
// payload; after interruption the server supplies the acknowledged offset.
func (p *dynamicProjection) applyMutation(ctx context.Context, s *drive.MutationScope, i localProjectionIntent) (drive.NamespaceNode, error) {
	m := i.Mutation
	if i.MetadataOnly {
		if m.Kind != "move" || m.Directory || len(i.Data) != 0 || i.Payload != "" {
			return drive.NamespaceNode{}, errProjectionDeferred
		}
		return s.Apply(ctx, m, nil)
	}
	if m.Size <= nativeCaptureLimit {
		return s.Apply(ctx, m, i.Data)
	}
	if p.largeStore == nil || m.Directory || m.Size > projectionMaxBytes {
		return drive.NamespaceNode{}, errProjectionDeferred
	}
	if m.Kind == "move" {
		return drive.NamespaceNode{}, errProjectionDeferred
	}
	if m.Kind == "update" {
		// A resumable session may not enforce If-Match at commit. Preserve
		// this edited version as a separate cloud binary; never silently
		// replace the original. Persist its new ID before starting upload.
		if i.ConflictCopy == nil {
			id, e := s.Reserve(ctx)
			if e != nil {
				return drive.NamespaceNode{}, e
			}
			if p.reserveCheckpoint == nil {
				return drive.NamespaceNode{}, errors.New("missing scope checkpoint")
			}
			if e = p.reserveCheckpoint(s); e != nil {
				return drive.NamespaceNode{}, e
			}
			alt := drive.NamespaceMutation{Kind: "create", ID: id, Parent: m.Parent, Name: "HND-edited-" + m.SHA256[:20] + "-" + id + ".bin", Size: m.Size, SHA256: m.SHA256}
			i.ConflictCopy = &alt
			if e = p.saveLocal(i); e != nil {
				return drive.NamespaceNode{}, e
			}
		}
		alt := *i.ConflictCopy
		if alt.Kind != "create" || alt.ID == m.ID || alt.Parent != m.Parent || alt.Size != m.Size || alt.SHA256 != m.SHA256 {
			return drive.NamespaceNode{}, errors.New("conflict copy intent mismatch")
		}
		node, e := p.resumableIntent(ctx, s, i, alt)
		if e != nil {
			return drive.NamespaceNode{}, e
		}
		i.ConflictAck = &node
		if e = p.saveLocal(i); e != nil {
			return drive.NamespaceNode{}, e
		}
		return drive.NamespaceNode{}, journal.ErrConflict
	}
	if m.Kind != "create" {
		return drive.NamespaceNode{}, errProjectionDeferred
	}
	return p.resumableIntent(ctx, s, i, m)
}
func (p *dynamicProjection) resumableIntent(ctx context.Context, s *drive.MutationScope, i localProjectionIntent, m drive.NamespaceMutation) (drive.NamespaceNode, error) {
	name := p.localIntentPath() + ".session.dpapi"
	var src io.ReaderAt = bytes.NewReader(i.Data)
	if i.Payload != "" {
		f, e := p.openPayload(i)
		if e != nil {
			return drive.NamespaceNode{}, e
		}
		defer f.Close()
		src = f
	}
	var state drive.ResumableCreation
	st, e := os.Lstat(name)
	if errors.Is(e, os.ErrNotExist) {
		state, e = s.BeginCreation(ctx, m, src)
		if e != nil {
			return drive.NamespaceNode{}, e
		}
		raw, e := json.Marshal(state)
		if e != nil {
			return drive.NamespaceNode{}, e
		}
		sealed, e := p.largeStore.SealFixtureScope(raw)
		if e != nil {
			return drive.NamespaceNode{}, e
		}
		f, e := os.CreateTemp(filepath.Dir(name), ".upload-session-")
		if e != nil {
			return drive.NamespaceNode{}, e
		}
		defer os.Remove(f.Name())
		_, e = f.Write(sealed)
		if e == nil {
			e = f.Sync()
		}
		e = errors.Join(e, f.Close())
		if e != nil {
			return drive.NamespaceNode{}, e
		}
		a, e := windows.UTF16PtrFromString(f.Name())
		if e != nil {
			return drive.NamespaceNode{}, e
		}
		b, e := windows.UTF16PtrFromString(name)
		if e != nil {
			return drive.NamespaceNode{}, e
		}
		if e = windows.MoveFileEx(a, b, windows.MOVEFILE_WRITE_THROUGH); e != nil {
			return drive.NamespaceNode{}, e
		}
	} else {
		if e != nil || !st.Mode().IsRegular() || st.Size() > 2<<20 {
			return drive.NamespaceNode{}, errors.New("invalid queue transfer state")
		}
		raw, e := os.ReadFile(name)
		if e != nil {
			return drive.NamespaceNode{}, e
		}
		raw, e = p.largeStore.UnsealFixtureScope(raw)
		if e != nil {
			return drive.NamespaceNode{}, e
		}
		if json.Unmarshal(raw, &state) != nil {
			return drive.NamespaceNode{}, errors.New("invalid protected queue transfer")
		}
	}
	// Bind even a legitimate session to this exact immutable intent.
	a := state.Mutation
	if a.ID != m.ID || a.Parent != m.Parent || a.Name != m.Name || a.Kind != m.Kind || a.Directory != m.Directory || a.SHA256 != m.SHA256 || a.Size != m.Size {
		return drive.NamespaceNode{}, errors.New("queue transfer binding mismatch")
	}
	progress, e := s.ContinueCreation(ctx, state, src, 0)
	if e != nil {
		return drive.NamespaceNode{}, e
	}
	if !progress.Done || progress.Offset != m.Size {
		return drive.NamespaceNode{}, errors.New("queue transfer acknowledgement missing")
	}
	return progress.Node, nil
}
func (p *dynamicProjection) openManaged(ctx context.Context, f drive.File, src drive.Source) (*os.File, error) {
	cache := p.fs.provider.cache
	file, e := cache.Open(ctx, f, src)
	if !errors.Is(e, drive.ErrCacheBudget) || src == nil || p.cachePolicy == nil || p.cacheRemote == nil || f.Size == nil {
		return file, e
	}
	policy, e := p.cachePolicy()
	if e != nil {
		return nil, e
	}
	// Keep the requested ID across all versions, including older snapshots.
	policy.KeepIDs[f.ID] = true
	report, e := cache.Reclaim(ctx, *f.Size, policy, p.cacheRemote)
	p.cacheReclaimed += report.Bytes
	if e != nil {
		return nil, e
	}
	return cache.Open(ctx, f, src)
}
