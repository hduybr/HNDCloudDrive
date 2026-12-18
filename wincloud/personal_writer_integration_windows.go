//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

type PersonalWriteAcceptance struct {
	Folder                                                            string
	LocalCreated, QueueOnC, RemoteCreated, SameCloudID, RemoteUpdated bool
	VerifiedByteContent, QueueDrained, NoUserDialog, LocalConverted   bool
}

// CheckPersonalTwoWaySynthetic uses the SAME projection queue, CFAPI write,
// reservation checkpoint and optimistic cloud Apply as the real personal
// writer, but restricts all remote changes to a brand new generated folder.
// It cannot touch any existing document from the person's real My Drive.
func CheckPersonalTwoWaySynthetic(ctx context.Context, c *drive.Client, s *auth.WindowsStore) (out PersonalWriteAcceptance, err error) {
	if err = workerAccount(ctx, c, s); err != nil {
		return
	}
	account, e := c.AccountID(ctx)
	if e != nil {
		return out, e
	}
	scope, e := drive.NewMutationScope(ctx, c)
	if e != nil {
		return out, e
	}
	out.Folder = scope.Root.Name
	index, e := drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if e != nil {
		return out, e
	}
	dir, e := os.MkdirTemp("", "hnd-personal-2way-synthetic-")
	if e != nil {
		return out, e
	}
	p, e := openProjectionNamed(dir, account, index, personalHydration{c, account}, true, "My Drive (Read Only)")
	if e != nil {
		return out, e
	}
	defer func() { err = errors.Join(err, p.fs.Disconnect()) }()
	p.largeStore = s
	p.reserveCheckpoint = func(scope *drive.MutationScope) error {
		return saveQueueEnrollment(dir, s, account, scope)
	}
	q, e := p.queue()
	if e != nil {
		return out, e
	}
	original := []byte("HND CloudDrive real CFAPI two-way synthetic document")
	path := filepath.Join(p.fs.path, "Generated-document.txt")
	if e = os.WriteFile(path, original, 0600); e != nil {
		return out, e
	}
	out.LocalCreated = true
	n, e := q.capture()
	if e != nil || n != 1 {
		return out, errors.Join(e, errors.New("synthetic Windows file was not durably captured"))
	}
	out.QueueOnC = true
	jobs, e := q.pending()
	if e != nil || len(jobs) != 1 || string(jobs[0].Intent.Data) != string(original) {
		return out, errors.New("synthetic queue immutable C: snapshot mismatch")
	}
	report, e := q.drain(ctx, scope)
	if e != nil || report.Applied != 1 {
		return out, errors.Join(e, errors.New("synthetic file upload was not acknowledged"))
	}
	out.RemoteCreated = true
	queued, e := q.pending()
	if e != nil || len(queued) != 0 {
		return out, errors.New("completed synthetic job unexpectedly pending")
	}
	out.QueueDrained = true
	var created drive.NamespaceNode
	for _, n := range p.state.Applied.Nodes {
		created = n
	}
	if created.File.ID == "" || created.Parent != scope.Root.ID {
		return out, errors.New("created Google identity missing")
	}
	out.SameCloudID = true
	info, e := p.inspect(path, created, true)
	if e != nil || info.dirty {
		return out, errors.Join(e, errors.New("Windows conversion did not become clean"))
	}
	out.LocalConverted = true
	current, e := c.Metadata(ctx, created.File.ID)
	if e != nil || current.Trashed || current.SHA256 != created.File.SHA256 {
		return out, errors.New("uploaded Google file not verified")
	}
	body, e := c.Download(ctx, current)
	if e != nil {
		return out, e
	}
	bytesRead, e := io.ReadAll(io.LimitReader(body, 1<<20))
	e = errors.Join(e, body.Close())
	if e != nil || string(bytesRead) != string(original) {
		return out, errors.New("remote created Google content differs from C: snapshot")
	}
	out.VerifiedByteContent = true
	// Allow Drive metadata to become fully visible after a generated upload.
	time.Sleep(180 * time.Millisecond)
	edited := []byte("Updated from Windows Cloud Files; same Google ID")
	if e = os.WriteFile(path, edited, 0600); e != nil {
		return out, e
	}
	n, e = q.capture()
	if e != nil || n != 1 {
		return out, errors.Join(e, errors.New("synthetic content edit not staged"))
	}
	report, e = q.drain(ctx, scope)
	if e != nil || report.Applied != 1 {
		return out, errors.Join(e, errors.New("synthetic conditional update not acknowledged"))
	}
	next, e := c.Metadata(ctx, created.File.ID)
	if e != nil || next.ID != created.File.ID || next.SHA256 != namespaceHash(string(edited)) {
		return out, errors.New("conditional Google update changed file ID/content")
	}
	out.RemoteUpdated = true
	out.NoUserDialog = true
	return out, nil
}
