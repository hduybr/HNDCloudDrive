//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

const transferSize int64 = 12*1024*1024 + 123
const uploadCheckpoint = 76
const downloadCheckpoint = 77

type durableTransferState struct {
	Account    string
	Creation   drive.ResumableCreation
	Uploaded   int64
	Complete   *drive.File
	Downloaded int64
}
type DurableTransferReport struct {
	Bytes, UploadResumeOffset, DownloadResumeOffset  int64
	UploadMillis, DownloadMillis                     int64
	Created, ChecksumVerified, CacheVerified, SameID bool
}

func saveTransferState(dir string, s *auth.WindowsStore, v durableTransferState) error {
	raw, e := json.Marshal(v)
	if e != nil {
		return e
	}
	sealed, e := s.SealFixtureScope(raw)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".transfer-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(sealed)
	if e == nil {
		e = f.Sync()
	}
	e = errors.Join(e, f.Close())
	if e != nil {
		return e
	}
	a, e := windows.UTF16PtrFromString(f.Name())
	if e != nil {
		return e
	}
	b, e := windows.UTF16PtrFromString(filepath.Join(dir, "transfer.dpapi"))
	if e != nil {
		return e
	}
	return windows.MoveFileEx(a, b, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
func loadTransferState(dir string, s *auth.WindowsStore, account string) (v durableTransferState, err error) {
	p := filepath.Join(dir, "transfer.dpapi")
	st, e := os.Lstat(p)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 2<<20 {
		return v, errors.New("transfer state unavailable")
	}
	b, e := os.ReadFile(p)
	if e != nil {
		return v, e
	}
	b, e = s.UnsealFixtureScope(b)
	if e != nil {
		return v, e
	}
	if json.Unmarshal(b, &v) != nil || v.Account != account || v.Creation.Mutation.Size != transferSize || v.Uploaded < 0 || v.Uploaded > transferSize || v.Downloaded < 0 || v.Downloaded > transferSize {
		return v, errors.New("transfer state mismatch")
	}
	return
}
func streamFixture(dir string) (string, error) {
	f, e := os.OpenFile(filepath.Join(dir, "upload.snapshot"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return "", e
	}
	h := sha256.New()
	n, e := io.CopyN(io.MultiWriter(f, h), rand.Reader, transferSize)
	if e == nil && n != transferSize {
		e = io.ErrUnexpectedEOF
	}
	if e == nil {
		e = f.Sync()
	}
	if e = errors.Join(e, f.Close()); e != nil {
		return "", e
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func stableTransferFile(path string) (*os.File, error) {
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return nil, e
	}
	h, e := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_SEQUENTIAL_SCAN, 0)
	if e != nil {
		return nil, e
	}
	var b windows.ByHandleFileInformation
	if e = windows.GetFileInformationByHandle(h, &b); e != nil || b.NumberOfLinks != 1 || b.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 || int64(uint64(b.FileSizeHigh)<<32|uint64(b.FileSizeLow)) != transferSize {
		windows.CloseHandle(h)
		return nil, errors.New("invalid immutable transfer snapshot")
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		windows.CloseHandle(h)
		return nil, errors.New("transfer snapshot handle unavailable")
	}
	return f, nil
}
func downloadDurable(ctx context.Context, c *drive.Client, s *auth.WindowsStore, dir string, v *durableTransferState, limit int) error {
	if v.Complete == nil || v.Complete.Size == nil || *v.Complete.Size != transferSize {
		return errors.New("upload completion missing")
	}
	path := filepath.Join(dir, "download.partial")
	flags := os.O_RDWR
	if v.Downloaded == 0 {
		flags |= os.O_CREATE | os.O_EXCL
	}
	f, e := os.OpenFile(path, flags, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Size() < v.Downloaded || st.Size() > transferSize {
		return errors.New("partial download length mismatch")
	}
	// A crash between write and checkpoint can leave an uncommitted tail.
	// Re-fetch that tail; never publish it based on length alone.
	if st.Size() != v.Downloaded {
		if e = f.Truncate(v.Downloaded); e != nil {
			return e
		}
	}
	if _, e = f.Seek(v.Downloaded, io.SeekStart); e != nil {
		return e
	}
	for count := 0; v.Downloaded < transferSize && (limit == 0 || count < limit); count++ {
		start := v.Downloaded
		end := start + drive.TransferChunk
		if end > transferSize {
			end = transferSize
		}
		body, e := c.DownloadRange(ctx, *v.Complete, start, end)
		if e != nil {
			return e
		}
		n, e := io.CopyN(f, body, end-start)
		var extra [1]byte
		if e == nil {
			if k, x := io.ReadFull(body, extra[:]); k != 0 || !errors.Is(x, io.EOF) {
				e = errors.New("unexpected range body size")
			}
		}
		e = errors.Join(e, body.Close())
		if e != nil || n != end-start {
			return errors.Join(e, io.ErrUnexpectedEOF)
		}
		if e = f.Sync(); e != nil {
			return e
		}
		v.Downloaded = end
		if e = saveTransferState(dir, s, *v); e != nil {
			return e
		}
	}
	return nil
}

// Three independent processes share the protected queue enrollment and
// private immutable snapshot directory. No pre-existing cloud file is
// modified. Session URI stays in DPAPI; reports contain byte counts only.
func CheckDurableTransfer(ctx context.Context, c *drive.Client, s *auth.WindowsStore, root, mode string) (out DurableTransferReport, err error) {
	lease, err := acquirePreview(root)
	if err != nil {
		return
	}
	defer lease.Close()
	if err = workerAccount(ctx, c, s); err != nil {
		return
	}
	account, err := c.AccountID(ctx)
	if err != nil {
		return
	}
	scope, err := loadQueueEnrollment(root, s, c, account)
	if err != nil {
		return
	}
	if err = scope.Verify(ctx); err != nil {
		return
	}
	dir := filepath.Join(root, "transfer")
	out.Bytes = transferSize
	if mode == "begin" {
		if err = os.Mkdir(dir, 0700); err != nil {
			return
		}
		digest, e := streamFixture(dir)
		if e != nil {
			return out, e
		}
		id, e := scope.Reserve(ctx)
		if e != nil {
			return out, e
		}
		if e = saveQueueEnrollment(root, s, account, scope); e != nil {
			return out, e
		}
		snap, e := stableTransferFile(filepath.Join(dir, "upload.snapshot"))
		if e != nil {
			return out, e
		}
		defer snap.Close()
		m := drive.NamespaceMutation{Kind: "create", ID: id, Parent: scope.Root.ID, Name: "resumable-fixture.bin", SHA256: digest, Size: transferSize}
		creation, e := scope.BeginCreation(ctx, m, snap)
		if e != nil {
			return out, e
		}
		state := durableTransferState{Account: account, Creation: creation}
		if e = saveTransferState(dir, s, state); e != nil {
			return out, e
		}
		progress, e := scope.ContinueCreation(ctx, creation, snap, 1)
		if e != nil || progress.Done || progress.Offset != drive.TransferChunk {
			return out, errors.Join(e, errors.New("upload checkpoint mismatch"))
		}
		state.Uploaded = progress.Offset
		if e = saveTransferState(dir, s, state); e != nil {
			return out, e
		}
		fmt.Printf("Durable upload checkpoint: total=%d acknowledged=%d\n", transferSize, state.Uploaded)
		os.Exit(uploadCheckpoint)
	}
	if mode != "resume" && mode != "download" {
		return out, errors.New("unknown durable transfer mode")
	}
	if err = privateDir(dir); err != nil {
		return
	}
	state, err := loadTransferState(dir, s, account)
	if err != nil {
		return
	}
	if mode == "resume" {
		if state.Uploaded != drive.TransferChunk || state.Complete != nil || state.Downloaded != 0 {
			return out, errors.New("upload checkpoint missing")
		}
		out.UploadResumeOffset = state.Uploaded
		snap, e := stableTransferFile(filepath.Join(dir, "upload.snapshot"))
		if e != nil {
			return out, e
		}
		defer snap.Close()
		start := time.Now()
		result, e := scope.ContinueCreation(ctx, state.Creation, snap, 0)
		if e != nil || !result.Done || result.Offset != transferSize {
			return out, errors.Join(e, errors.New("resumed upload incomplete"))
		}
		state.Complete = &result.Node.File
		state.Uploaded = transferSize
		if e = saveTransferState(dir, s, state); e != nil {
			return out, e
		}
		out.UploadMillis = time.Since(start).Milliseconds()
		out.Created = true
		if e = downloadDurable(ctx, c, s, dir, &state, 1); e != nil {
			return out, e
		}
		if state.Downloaded != drive.TransferChunk {
			return out, errors.New("download checkpoint mismatch")
		}
		fmt.Printf("Durable upload resumed: %+v; download checkpoint=%d\n", out, state.Downloaded)
		os.Exit(downloadCheckpoint)
	}
	if state.Complete == nil || state.Uploaded != transferSize || state.Downloaded != drive.TransferChunk {
		return out, errors.New("durable download checkpoint missing")
	}
	out.DownloadResumeOffset = state.Downloaded
	start := time.Now()
	if err = downloadDurable(ctx, c, s, dir, &state, 0); err != nil {
		return
	}
	snap, err := stableTransferFile(filepath.Join(dir, "download.partial"))
	if err != nil {
		return
	}
	defer snap.Close()
	h := sha256.New()
	n, err := io.Copy(h, snap)
	if err != nil || n != transferSize || hex.EncodeToString(h.Sum(nil)) != state.Creation.Mutation.SHA256 {
		return out, errors.New("resumed download hash mismatch")
	}
	out.ChecksumVerified = true
	out.DownloadMillis = time.Since(start).Milliseconds()
	latest, err := c.Metadata(ctx, state.Complete.ID)
	if err != nil || latest.Trashed || latest.ID != state.Creation.Mutation.ID || latest.SHA256 != state.Creation.Mutation.SHA256 {
		return out, errors.New("remote resumed identity mismatch")
	}
	out.SameID = true
	out.Created = true
	if _, err = snap.Seek(0, io.SeekStart); err != nil {
		return
	}
	cache, err := drive.OpenManagedCache(filepath.Join(dir, "cache"), 32<<20, 2)
	if err != nil {
		return
	}
	r, err := cache.Open(ctx, latest, transferSnapshot{snap})
	if err != nil {
		return
	}
	r.Close()
	r, err = cache.Open(ctx, latest, nil)
	if err != nil {
		return
	}
	h.Reset()
	n, err = io.Copy(h, r)
	r.Close()
	if err != nil || n != transferSize || hex.EncodeToString(h.Sum(nil)) != latest.SHA256 {
		return out, errors.New("resumed cache hash mismatch")
	}
	out.CacheVerified = true
	return
}

type transferSnapshot struct{ file *os.File }

func (s transferSnapshot) Download(_ context.Context, f drive.File) (io.ReadCloser, error) {
	if f.Size == nil || *f.Size != transferSize {
		return nil, errors.New("transfer cache size mismatch")
	}
	return io.NopCloser(io.NewSectionReader(s.file, 0, *f.Size)), nil
}
