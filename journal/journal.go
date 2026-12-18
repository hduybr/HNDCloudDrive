// Package journal provides a persistent queue of immutable local file snapshots.
package journal

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var ErrConflict = errors.New("remote version conflict")

type Job struct {
	ID          string `json:"id"`
	Path        string `json:"path"`
	BaseVersion string `json:"base_version"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
}

// Remote must conditionally commit against BaseVersion, treat an already
// committed identical job as success, and verify content before acknowledgement.
type Remote interface {
	Put(context.Context, Job, io.Reader) error
}

type Journal struct {
	dir    string
	mu     sync.Mutex
	worker sync.Mutex
}

func Open(dir string) (*Journal, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return &Journal{dir: dir}, nil
}

func validPath(p string) bool {
	if p == "" || p == "." || path.IsAbs(p) || path.Clean(p) != p || strings.HasPrefix(p, "../") || p == ".." || strings.ContainsAny(p, "\\:\x00") {
		return false
	}
	return true
}

func (q *Journal) blob(id string) string     { return filepath.Join(q.dir, id+".blob") }
func (q *Journal) manifest(id string) string { return filepath.Join(q.dir, id+".json") }

func writeNew(dst string, src io.Reader) (int64, error) {
	f, err := os.CreateTemp(filepath.Dir(dst), ".pending-")
	if err != nil {
		return 0, err
	}
	defer os.Remove(f.Name())
	n, e := io.Copy(f, src)
	if e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return n, e
	}
	return n, os.Rename(f.Name(), dst)
}

// Stage records a complete immutable snapshot before making the job visible.
func (q *Journal) Stage(relative, base string, src io.Reader) (Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	// Read names only. StageChanged already has the full ordered list.
	entries, err := os.ReadDir(q.dir)
	if err != nil {
		return Job{}, err
	}
	var last string
	for i := len(entries) - 1; i >= 0; i-- {
		if id, ok := strings.CutSuffix(entries[i].Name(), ".json"); ok {
			if _, err := sequence(id); err != nil {
				return Job{}, err
			}
			last = id
			break
		}
	}
	return q.stageLocked(relative, base, src, "", last)
}

// StageChanged skips unchanged content and duplicate notifications. The caller
// must hold a stable read handle throughout both passes. A second checksum
// check rejects unstable snapshots. The baseline must come from the last
// confirmed remote version; this offline preview never flushes real jobs.
func (q *Journal) StageChanged(relative, base, baseline string, src io.ReadSeeker) (Job, bool, error) {
	return q.stageChanged(relative, base, baseline, src, 0)
}

var ErrFull = errors.New("snapshot limit reached")

// StageChangedLimited applies a queue-wide cap under the same lock as
// deduplication. An unchanged file needs no slot, even at the limit.
func (q *Journal) StageChangedLimited(relative, base, baseline string, src io.ReadSeeker, limit int) (Job, bool, error) {
	if limit < 1 {
		return Job{}, false, errors.New("positive snapshot limit required")
	}
	return q.stageChanged(relative, base, baseline, src, limit)
}

func (q *Journal) stageChanged(relative, base, baseline string, src io.ReadSeeker, limit int) (Job, bool, error) {
	if !validPath(relative) {
		return Job{}, false, errors.New("invalid relative path")
	}
	b, err := hex.DecodeString(baseline)
	if err != nil || len(b) != sha256.Size {
		return Job{}, false, errors.New("invalid baseline checksum")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	jobs, err := q.pending()
	if err != nil {
		return Job{}, false, err
	}
	previous := strings.ToLower(baseline)
	for i := len(jobs) - 1; i >= 0; i-- {
		if jobs[i].Path == relative {
			previous = jobs[i].SHA256
			break
		}
	}
	if _, err = src.Seek(0, io.SeekStart); err != nil {
		return Job{}, false, err
	}
	h := sha256.New()
	if _, err = io.Copy(h, src); err != nil {
		return Job{}, false, err
	}
	digest := hex.EncodeToString(h.Sum(nil))
	if digest == previous {
		return Job{}, false, nil
	}
	if _, err = src.Seek(0, io.SeekStart); err != nil {
		return Job{}, false, err
	}
	if limit > 0 && len(jobs) >= limit {
		return Job{}, false, ErrFull
	}
	var last string
	if len(jobs) > 0 {
		last = jobs[len(jobs)-1].ID
	}
	job, err := q.stageLocked(relative, base, src, digest, last)
	return job, err == nil, err
}

// The original ID format sorts lexically. Treat its numeric field as a
// logical sequence if the system clock repeats or goes backwards.
func sequence(id string) (int64, error) {
	if len(id) == 53 && id[20] == '-' {
		n, err := strconv.ParseInt(id[:20], 10, 64)
		if err == nil && n >= 0 && id[0] == '0' && strings.Trim(id[21:], "0123456789abcdef") == "" {
			return n, nil
		}
	}
	return 0, errors.New("invalid snapshot ID")
}

func (q *Journal) stageLocked(relative, base string, src io.Reader, expected, last string) (Job, error) {
	if !validPath(relative) {
		return Job{}, fmt.Errorf("invalid relative path")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return Job{}, err
	}
	seq := time.Now().UnixNano()
	if last != "" {
		prev, e := sequence(last)
		if e != nil {
			return Job{}, e
		}
		if prev == math.MaxInt64 {
			return Job{}, errors.New("snapshot sequence exhausted")
		}
		if seq <= prev {
			seq = prev + 1
		}
	}
	id := fmt.Sprintf("%020d-%s", seq, hex.EncodeToString(nonce[:]))
	j := Job{ID: id, Path: relative, BaseVersion: base}
	h := sha256.New()
	n, err := writeNew(q.blob(id), io.TeeReader(src, h))
	if err != nil {
		return Job{}, err
	}
	j.Size, j.SHA256 = n, hex.EncodeToString(h.Sum(nil))
	if expected != "" && j.SHA256 != expected {
		_ = os.Remove(q.blob(id))
		return Job{}, errors.New("source changed during snapshot")
	}
	b, err := json.Marshal(j)
	if err != nil {
		return Job{}, err
	}
	if _, err = writeNew(q.manifest(id), strings.NewReader(string(b))); err != nil {
		return Job{}, err
	}
	return j, nil
}

// Validate the ID before using it to construct any filesystem path.
func (q *Journal) readJob(id string) (Job, error) {
	if _, err := sequence(id); err != nil {
		return Job{}, err
	}
	b, err := os.ReadFile(q.manifest(id))
	if err != nil {
		return Job{}, err
	}
	var j Job
	if err = json.Unmarshal(b, &j); err != nil {
		return Job{}, err
	}
	if !validPath(j.Path) || j.ID != id || j.Size < 0 || len(j.SHA256) != 64 || strings.Trim(j.SHA256, "0123456789abcdef") != "" {
		return Job{}, fmt.Errorf("invalid journal record %s", id)
	}
	return j, nil
}

func (q *Journal) pending() ([]Job, error) {
	// os.ReadDir already sorts by filename. All IDs have the same width.
	entries, err := os.ReadDir(q.dir)
	if err != nil {
		return nil, err
	}
	var jobs []Job
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok {
			continue
		}
		if !entry.Type().IsRegular() {
			return nil, errors.New("invalid snapshot manifest")
		}
		j, err := q.readJob(id)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

func (q *Journal) Pending() ([]Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.pending()
}

// FlushOne retains the journal on errors or conflicts. No remote deletes.
// Serialize workers in this initial implementation; do not hold the journal
// lock during a network upload, allowing new saves to enqueue concurrently.
func (q *Journal) FlushOne(ctx context.Context, remote Remote) (bool, error) {
	return q.FlushMatching(ctx, remote, nil)
}

// FlushMatching skips blocked paths without removing any pending data.
// The selector must not call the journal. The first eligible job is processed;
// the engine must block an entire conflicted path to preserve its save order.
func (q *Journal) FlushMatching(ctx context.Context, remote Remote, eligible func(Job) bool) (bool, error) {
	q.worker.Lock()
	defer q.worker.Unlock()
	q.mu.Lock()
	jobs, err := q.pending()
	q.mu.Unlock()
	if err != nil || len(jobs) == 0 {
		return false, err
	}
	var j Job
	for _, candidate := range jobs {
		if eligible == nil || eligible(candidate) {
			j = candidate
			break
		}
	}
	if j.ID == "" {
		return false, nil
	}
	f, err := os.Open(q.blob(j.ID))
	if err != nil {
		return false, err
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil || n != j.Size || hex.EncodeToString(h.Sum(nil)) != j.SHA256 {
		f.Close()
		return false, fmt.Errorf("snapshot integrity check failed: %s", j.ID)
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return false, err
	}
	err = remote.Put(ctx, j, f)
	closeErr := f.Close()
	if err != nil {
		return false, err
	}
	if closeErr != nil {
		return false, closeErr
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	// Delete the manifest first: an interrupted cleanup leaves an orphan blob,
	// never a pending job without its data.
	if err = os.Remove(q.manifest(j.ID)); err != nil {
		return false, err
	}
	// A failed cleanup only leaves an orphan, not an unacknowledged write.
	_ = os.Remove(q.blob(j.ID))
	return true, nil
}
