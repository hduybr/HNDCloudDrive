//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/journal"
)

// This stand-in for a create-only server is deliberately limited to one
// generated file, one fixed base and an app-created scratch directory.
// It has no network client, actual Google IDs, or caller-provided paths.
type sampleArchive struct{ dir string }

const workspaceBase = "generated-workspace-v1"

var sampleVersionID = regexp.MustCompile("^0[0-9]{19}-[0-9a-f]{32}$")
var errSampleAckLost = errors.New("simulated lost publication acknowledgement")

func (a sampleArchive) destination(j journal.Job) (string, error) {
	if j.Path != sampleDocument || j.BaseVersion != workspaceBase || !sampleVersionID.MatchString(j.ID) || j.Size <= 0 || j.Size > sampleMaxSize || !validHash(j.SHA256) {
		return "", errors.New("outside generated workspace scope")
	}
	if err := privateDir(a.dir); err != nil {
		return "", err
	}
	return filepath.Join(a.dir, j.ID+".txt"), nil
}

func (a sampleArchive) Put(ctx context.Context, j journal.Job, snapshot io.Reader) error {
	path, err := a.destination(j)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	f, err := os.CreateTemp(a.dir, ".incoming-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	d := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, d), io.LimitReader(snapshot, j.Size+1))
	if err == nil && (n != j.Size || hex.EncodeToString(d.Sum(nil)) != j.SHA256) {
		err = errors.New("generated snapshot integrity check failed")
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	src, err := windows.UTF16PtrFromString(f.Name())
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	// Same directory, no overwrite and no cross-volume copy fallback.
	err = windows.MoveFileEx(src, dst, windows.MOVEFILE_WRITE_THROUGH)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) && !errors.Is(err, windows.ERROR_FILE_EXISTS) {
		return err
	}
	// Reconcile a lost acknowledgement without replacing anything. Validate
	// both the attempted bytes above and the single-link regular copy here.
	digest, readErr := installHash(path, j.Size)
	if readErr != nil || digest != j.SHA256 {
		return journal.ErrConflict
	}
	return ctx.Err()
}

type sampleLostAck struct{ archive sampleArchive }

func (a sampleLostAck) Put(ctx context.Context, j journal.Job, r io.Reader) error {
	if err := a.archive.Put(ctx, j, r); err != nil {
		return err
	}
	return errSampleAckLost
}

func exerciseWorkspaceCopies(ctx context.Context, root string) error {
	dirs := []string{"Workspace", "Archive", "Queue"}
	if err := privateDir(root); err != nil {
		return err
	}
	for _, d := range dirs {
		p := filepath.Join(root, d)
		if err := os.Mkdir(p, 0700); err != nil {
			return err
		}
		if err := privateDir(p); err != nil {
			return err
		}
	}
	qdir := filepath.Join(root, "Queue")
	q, err := journal.Open(qdir)
	if err != nil {
		return err
	}
	sample := filepath.Join(root, "Workspace", sampleDocument)
	archive := sampleArchive{filepath.Join(root, "Archive")}
	var jobs []journal.Job
	for _, version := range []string{"generated-A", "generated-B", "generated-C"} {
		if err = os.WriteFile(sample, []byte(version), 0600); err != nil {
			return err
		}
		f, e := os.Open(sample)
		if e != nil {
			return e
		}
		job, e := q.Stage(sampleDocument, workspaceBase, f)
		if e = errors.Join(e, f.Close()); e != nil {
			return e
		}
		jobs = append(jobs, job)
	}
	if ok, e := q.FlushOne(ctx, sampleLostAck{archive}); ok || !errors.Is(e, errSampleAckLost) {
		return errors.New("unable to verify lost acknowledgement")
	}
	q, err = journal.Open(qdir)
	if err != nil {
		return err
	}
	pending, err := q.Pending()
	if err != nil {
		return err
	}
	if len(pending) != len(jobs) || pending[0] != jobs[0] {
		return errors.New("unacknowledged version was lost")
	}
	for range jobs {
		if ok, e := q.FlushOne(ctx, archive); e != nil || !ok {
			return errors.Join(errors.New("version publication did not complete"), e)
		}
	}
	pending, err = q.Pending()
	if err != nil {
		return err
	}
	if len(pending) != 0 {
		return errors.New("unexpected pending versions")
	}
	if err = os.Remove(sample); err != nil {
		return err
	}
	entries, err := os.ReadDir(archive.dir)
	if err != nil {
		return err
	}
	if len(entries) != len(jobs) {
		return errors.New("unexpected archive count")
	}
	for _, j := range jobs {
		p, e := archive.destination(j)
		if e != nil {
			return e
		}
		sum, e := installHash(p, j.Size)
		if e != nil || sum != j.SHA256 {
			return errors.New("archived version does not match the saved content")
		}
	}
	return nil
}

// RunWorkspaceSelfTest only accepts the OS temporary directory, creates
// generated files and removes only its own newly created scratch tree.
func RunWorkspaceSelfTest() (err error) {
	base := os.TempDir()
	if err = privateDir(base); err != nil {
		return err
	}
	root, err := os.MkdirTemp(base, "HND-workspace-selftest-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(root)) }()
	return exerciseWorkspaceCopies(context.Background(), root)
}
