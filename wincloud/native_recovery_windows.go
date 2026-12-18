//go:build windows && amd64

package wincloud

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"hnd/clouddrive/drive"
)

// Legacy identities consist of the Drive ID alone. New identity stamps
// prove which exact payload was installed, even when it is dehydrated.
func encodeNativeIdentity(f drive.File) string { return "HND1|" + f.ID + "|" + f.SHA256 }
func decodeNativeIdentity(raw string) (id, stamp string, ok bool) {
	if !strings.Contains(raw, "|") {
		return raw, "", raw != "" && len(raw) <= 512
	}
	parts := strings.Split(raw, "|")
	if len(parts) != 3 || parts[0] != "HND1" || parts[1] == "" || len(parts[1]) > 440 || len(raw) > 512 {
		return "", "", false
	}
	h, e := hex.DecodeString(parts[2])
	if e != nil || len(h) != 32 || strings.ToLower(parts[2]) != parts[2] {
		return "", "", false
	}
	return parts[1], parts[2], true
}
func (p *persistentNative) recoverInstalled(ctx context.Context) error {
	if e := p.n.check(); e != nil {
		return e
	}
	r := p.store.record
	pendingKey := ""
	if r.Pending != nil {
		for key, initial := range p.n.entries {
			if initial.ID == r.Pending.ID {
				if !validNativeMeta(*r.Pending, initial) {
					return errors.New("invalid pending native metadata")
				}
				pendingKey = key
				break
			}
		}
		if pendingKey == "" {
			return errors.New("unknown pending native file")
		}
	}
	state := p.w.engine.Snapshot()
	for _, key := range p.w.keys {
		initial := p.n.entries[key]
		meta := p.store.record.Current[initial.ID]
		pending := key == pendingKey
		if pending {
			meta = *r.Pending
		}
		entry, ok := state.Files[key]
		if !ok || entry.ID != initial.ID {
			return errors.New("native recovery enrollment mismatch")
		}
		if !pending && entry.SHA256 == meta.SHA256 {
			continue
		}
		// No payload guessing. A clean stamp and exact cache are required.
		info, e := p.n.inspect(key)
		if e != nil {
			return e
		}
		if info.dirty || info.directory || meta.Size == nil || info.size != *meta.Size || info.stamp != meta.SHA256 {
			return errors.New("ambiguous interrupted native transaction; all versions retained")
		}
		if e = p.w.engine.RecoverInstalledBaseline(ctx, key, meta); e != nil {
			return e
		}
		if pending {
			if e = p.store.after(meta); e != nil {
				return e
			}
		}
		p.n.fs.provider.mu.Lock()
		p.n.fs.provider.byID[initial.ID] = meta
		p.n.fs.provider.mu.Unlock()
		p.n.fence(initial.ID, false)
		p.out.RecoveredTransitions++
	}
	return nil
}

const transitionExitCode = 74

func transitionBody(size int64) string { return strings.Repeat("R", int(size)) }
func (p *persistentNative) transitionCrash(ctx context.Context) error {
	key := p.untouched
	initial := p.n.entries[key]
	meta := p.store.record.Current[initial.ID]
	info, e := p.n.inspect(key)
	if e != nil || info.dirty || info.partial || meta.SHA256 != initial.SHA256 || meta.Size == nil || *meta.Size <= 0 {
		return errors.New("transition fixture must be clean and hydrated")
	}
	if e = p.read(key, meta.SHA256); e != nil {
		return e
	}
	body := transitionBody(*meta.Size)
	if namespaceHash(body) == meta.SHA256 {
		return errors.New("transition fixture replacement not distinct")
	}
	if e = p.w.connect(ctx); e != nil {
		return e
	}
	if _, e = p.remote.WriteFixture(ctx, initial.ID, meta.SHA256, body); e != nil {
		return e
	}
	p.w.remote.ready = false
	p.n.adapters[key].afterMeta = func(f drive.File) error {
		if f.SHA256 != namespaceHash(body) || f.Size == nil || *f.Size != *meta.Size {
			return errors.New("unexpected transition target")
		}
		fmt.Printf("Native stamped transition checkpoint: same-size payload=%d bytes, exiting with %d before metadata commit\n", *meta.Size, transitionExitCode)
		os.Exit(transitionExitCode)
		return nil
	}
	return p.w.run(ctx, false, func() (bool, error) {
		if p.w.engine.Snapshot().Files[key].Conflict != "" {
			return false, errors.New("transition target unexpectedly conflicted")
		}
		return false, nil
	})
}
func (p *persistentNative) transitionVerify(ctx context.Context) error {
	if p.out.RecoveredTransitions != 1 {
		return errors.New("one interrupted transition was not recovered")
	}
	key := p.untouched
	meta := p.store.record.Current[p.n.entries[key].ID]
	if meta.Size == nil {
		return errors.New("recovered size missing")
	}
	want := namespaceHash(transitionBody(*meta.Size))
	if meta.SHA256 != want || p.w.engine.Snapshot().Files[key].SHA256 != want {
		return errors.New("recovered transition digest mismatch")
	}
	if e := p.read(key, want); e != nil {
		return e
	}
	if p.n.cache.Stats().Downloads != 0 || p.n.fs.Fetches() == 0 || p.n.fs.FetchError() != nil {
		return errors.New("recovered transition did not hydrate from cache")
	}
	p.out.CacheOnly = true
	p.out.Verified = 1
	for _, key := range []string{p.upload, p.inbound, p.conflict} {
		expected := map[string]string{p.upload: persistLocalEdit, p.inbound: persistCloudEdit, p.conflict: persistDirtyEdit}[key]
		if e := p.read(key, namespaceHash(expected)); e != nil {
			return e
		}
		p.out.Verified++
	}
	f, _, e := p.n.cache.OpenCached(ctx, p.n.entries[p.conflict].ID)
	if e != nil {
		return e
	}
	b, e := io.ReadAll(f)
	f.Close()
	if e != nil || string(b) != persistCompeting {
		return errors.New("existing conflict was lost")
	}
	p.out.ConflictRetained = true
	for _, key := range p.w.keys {
		if e = p.n.capture(key); e != nil {
			return e
		}
	}
	if e = p.w.summary(); e != nil {
		return e
	}
	if p.w.report.Pending != 1 || p.w.report.Conflicts != 1 {
		return errors.New("recovery staged unexpected upload")
	}
	p.out.Pending = 1
	p.out.Conflicts = 1
	p.out.NoEcho = true
	p.out.SameRoot = true
	return nil
}
