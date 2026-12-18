//go:build windows && amd64

package wincloud

import (
	"errors"
	"path/filepath"

	"hnd/clouddrive/drive"
)

// The original enrolled object may have been replaced by a normal NTFS file
// during an Office-style atomic save. It is safe to reopen only when a durable
// queue snapshot proves the replacement's exact bytes, NTFS identity, path,
// and unchanged cloud baseline. This does not adopt an arbitrary local file.
func validAtomicPending(n drive.NamespaceNode, i localProjectionIntent, relative string) bool {
	m := i.Mutation
	b := m.Before
	return m.Kind == "update" && m.ID != "" && m.ID == n.File.ID &&
		m.Parent == n.Parent && m.Name == n.File.Name &&
		!m.Directory && n.File.MimeType != drive.FolderMime &&
		i.Relative == relative && i.Key != "" &&
		b.File.ID == n.File.ID && b.File.Version == n.File.Version &&
		b.File.SHA256 == n.File.SHA256 && b.File.MD5 == n.File.MD5 &&
		b.File.MimeType == n.File.MimeType &&
		b.Parent == n.Parent && b.LocalName == n.LocalName &&
		b.File.Name == n.File.Name && n.LocalName == n.File.Name &&
		b.File.Size != nil && n.File.Size != nil && *b.File.Size == *n.File.Size
}
func (p *dynamicProjection) recoverAtomicAt(full string, n drive.NamespaceNode, jobs []queuedProjection) (bool, error) {
	rel, e := filepath.Rel(p.fs.path, full)
	if e != nil {
		return false, e
	}
	var candidate *localProjectionIntent
	for _, job := range jobs {
		if !validAtomicPending(n, job.Intent, rel) {
			continue
		}
		if candidate != nil {
			return false, errors.New("ambiguous atomic replacement queue retained")
		}
		copy := job.Intent
		candidate = &copy
	}
	if candidate == nil {
		return false, nil
	}
	f, info, e := p.openLocal(full, false, true)
	if e != nil {
		return false, e
	}
	if e = f.Close(); e != nil {
		return false, e
	}
	if info.ID != "" || info.Info.directory || info.Info.partial || !p.matchLocal(*candidate, info) {
		return false, nil
	}
	return true, nil
}

// Only invoked after a formerly enrolled local placeholder failed identity
// verification. Capture is local-only; Google is never contacted here.
func (p *dynamicProjection) pendingAtomicRecovery() ([]queuedProjection, error) {
	q, e := p.queue()
	if e != nil {
		return nil, e
	}
	if _, e = q.capture(); e != nil {
		return nil, e
	}
	return q.pending()
}
