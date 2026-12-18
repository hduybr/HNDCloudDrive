package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// RestoreCopy recovers a specific pending version without consuming it. The
// caller chooses a new path outside the queue. No provider is contacted.
func (q *Journal) RestoreCopy(job Job, dst string) error {
	q.worker.Lock()
	defer q.worker.Unlock()
	// Only the requested record is needed. The worker lock prevents
	// acknowledgement during recovery. Unrelated damage must not block rescue.
	if _, err := sequence(job.ID); err != nil {
		return err
	}
	st, err := os.Lstat(q.manifest(job.ID))
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errors.New("invalid snapshot manifest")
	}
	j, err := q.readJob(job.ID)
	if err != nil {
		return err
	}
	if j != job {
		return errors.New("requested version is no longer pending")
	}
	return q.copyPending(j, dst)
}

func (q *Journal) copyPending(j Job, dst string) error {
	dir := filepath.Dir(dst)
	parent, e := os.Stat(dir)
	if e != nil {
		return e
	}
	home, e := os.Stat(q.dir)
	if e != nil {
		return e
	}
	if os.SameFile(parent, home) {
		return errors.New("cannot restore inside the queue")
	}
	path := q.blob(j.ID)
	st, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() || st.Size() != j.Size {
		return errors.New("invalid snapshot file")
	}
	src, e := os.Open(path)
	if e != nil {
		return e
	}
	defer src.Close()
	if actual, e := src.Stat(); e != nil || !os.SameFile(st, actual) {
		return errors.New("snapshot replaced during recovery")
	}
	out, e := os.CreateTemp(dir, ".hnd-recovery-")
	if e != nil {
		return e
	}
	defer os.Remove(out.Name())
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(out, h), src)
	if e == nil && (n != j.Size || hex.EncodeToString(h.Sum(nil)) != j.SHA256) {
		e = errors.New("snapshot integrity check failed")
	}
	if e == nil {
		e = out.Sync()
	}
	if e = errors.Join(e, out.Close()); e != nil {
		return e
	}
	// Atomic no-replace publication on NTFS, even if another writer just saved.
	return os.Link(out.Name(), dst)
}
