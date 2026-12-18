//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"hnd/clouddrive/journal"
	"hnd/clouddrive/monitor"
)

const sampleDocument = "HND-test.txt"
const sampleMaxSize = 1 << 20
const sampleMaxVersions = 64

// Watch only the generated document while the local demo is open.
// History lives beside the mapped folder so deleting the sample cannot
// delete previously captured copies. There is no Google client here.
type demoHistory struct {
	root, folder string
	queue        *journal.Journal
	watcher      *monitor.Monitor
	cancel       context.CancelFunc
	done         chan error
	lastError    error // only accessed by the monitor, then by Stop after join
}

func startDemoHistory(root string) (*demoHistory, error) {
	parent := filepath.Dir(root)
	folder := filepath.Join(parent, "History")
	if err := privateDir(root); err != nil {
		return nil, err
	}
	if err := os.Mkdir(folder, 0700); err != nil {
		return nil, err
	}
	if err := privateDir(folder); err != nil {
		return nil, err
	}
	queueDir := filepath.Join(parent, "queue")
	if err := privateDir(queueDir); err != nil {
		return nil, err
	}
	q, err := journal.Open(queueDir)
	if err != nil {
		return nil, err
	}
	jobs, err := q.Pending()
	if err != nil || len(jobs) != 1 || jobs[0].Path != sampleDocument {
		return nil, errors.New("demo starting snapshot missing")
	}
	h := &demoHistory{root: root, folder: folder, queue: q, done: make(chan error, 1)}
	if err = h.export(jobs[0]); err != nil {
		return nil, err
	}
	track := monitor.Track{Name: sampleDocument, BaseVersion: jobs[0].BaseVersion, BaselineSHA256: jobs[0].SHA256}
	m, err := monitor.New(root, q, []monitor.Track{track})
	if err != nil {
		return nil, err
	}
	m.StageFile = func(name string, src io.ReadSeeker) (journal.Job, bool, error) {
		n, e := src.Seek(0, io.SeekEnd)
		if e != nil {
			return journal.Job{}, false, e
		}
		if n > sampleMaxSize {
			return journal.Job{}, false, errors.New("sample exceeds 1 MiB")
		}
		jobs, e := q.Pending()
		if e != nil {
			return journal.Job{}, false, e
		}
		if len(jobs) >= sampleMaxVersions {
			return journal.Job{}, false, errors.New("demo snapshot limit reached")
		}
		return q.StageChanged(name, track.BaseVersion, track.BaselineSHA256, src)
	}
	m.OnStage = func(j journal.Job) {
		if e := h.export(j); e != nil {
			h.lastError = e
		}
	}
	m.OnError = func(e error) { h.lastError = e }
	ctx, cancel := context.WithCancel(context.Background())
	h.watcher = m
	h.cancel = cancel
	go func() { h.done <- m.Run(ctx) }()
	return h, nil
}

func (h *demoHistory) export(j journal.Job) error {
	if j.Path != sampleDocument || j.Size > sampleMaxSize {
		return errors.New("unexpected demo version")
	}
	if e := privateDir(h.folder); e != nil {
		return e
	}
	dst := filepath.Join(h.folder, "HND-"+j.ID+".txt")
	return h.queue.RestoreCopy(j, dst)
}

// Catch saves that are still in the debounce window when the dialog closes.
// Missing files never trigger an upload, deletion or replacement.
func (h *demoHistory) stop() error {
	h.cancel()
	runErr := <-h.done
	if err := privateDir(h.root); err != nil {
		return errors.Join(err, runErr, h.lastError)
	}
	flushErr := h.watcher.Checkpoint(sampleDocument)
	if flushErr != nil {
		return errors.Join(fmt.Errorf("final sample checkpoint: %w", flushErr), runErr, h.lastError)
	}
	return errors.Join(runErr, h.lastError)
}
