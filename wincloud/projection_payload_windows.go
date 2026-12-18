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
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/drive"
)

func hashStableProjection(f *os.File, size int64) (string, error) {
	if size <= 0 || size > projectionMaxBytes {
		return "", errProjectionDeferred
	}
	if _, e := f.Seek(0, io.SeekStart); e != nil {
		return "", e
	}
	h := sha256.New()
	n, e := io.Copy(h, io.LimitReader(f, size+1))
	if e != nil || n != size {
		return "", errors.Join(e, errProjectionDeferred)
	}
	if _, e = f.Seek(0, io.SeekStart); e != nil {
		return "", e
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func validProjectionPayload(name string) bool {
	return filepath.IsLocal(name) && filepath.Base(name) == name && strings.HasPrefix(name, "payload-") && strings.HasSuffix(name, ".snapshot") && len(name) < 100
}
func (p *dynamicProjection) capturePayload(src *os.File, m drive.NamespaceMutation) (name string, err error) {
	dir := filepath.Join(filepath.Dir(p.file), "local-queue")
	if err = privateDir(dir); err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var used int64
	for _, v := range entries {
		if !strings.HasSuffix(v.Name(), ".snapshot") {
			continue
		}
		st, e := v.Info()
		if e != nil || !st.Mode().IsRegular() || st.Size() < 0 || st.Size() > projectionCacheBytes {
			return "", errors.New("invalid snapshot storage")
		}
		used += st.Size()
		if used > projectionCacheBytes {
			return "", errQueueFull
		}
	}
	if m.Size > projectionCacheBytes-used {
		return "", errQueueFull
	}
	f, err := os.CreateTemp(dir, "payload-*.snapshot")
	if err != nil {
		return "", err
	}
	path := f.Name()
	defer func() {
		if err != nil {
			f.Close()
			_ = os.Remove(path)
		}
	}()
	if _, err = src.Seek(0, io.SeekStart); err != nil {
		return
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(src, m.Size+1))
	if err != nil || n != m.Size || hex.EncodeToString(h.Sum(nil)) != m.SHA256 {
		return "", errors.Join(err, errProjectionDeferred)
	}
	if err = f.Sync(); err != nil {
		return
	}
	if err = f.Close(); err != nil {
		return
	}
	return filepath.Base(path), nil
}
func (p *dynamicProjection) openPayload(i localProjectionIntent) (*os.File, error) {
	if !validProjectionPayload(i.Payload) || i.Mutation.Size <= drive.PreviewMaxBytes || i.Mutation.Size > projectionMaxBytes {
		return nil, errors.New("invalid streamed payload identity")
	}
	dir := filepath.Join(filepath.Dir(p.file), "local-queue")
	if e := privateDir(dir); e != nil {
		return nil, e
	}
	path := filepath.Join(dir, i.Payload)
	u, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return nil, e
	}
	h, e := windows.CreateFile(u, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_SEQUENTIAL_SCAN, 0)
	if e != nil {
		return nil, e
	}
	var b windows.ByHandleFileInformation
	if e = windows.GetFileInformationByHandle(h, &b); e != nil || b.NumberOfLinks != 1 || b.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || int64(uint64(b.FileSizeHigh)<<32|uint64(b.FileSizeLow)) != i.Mutation.Size {
		windows.CloseHandle(h)
		return nil, errors.New("streamed snapshot identity mismatch")
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		windows.CloseHandle(h)
		return nil, errors.New("streamed snapshot handle unavailable")
	}
	return f, nil
}

type streamedProjectionSource struct {
	p *dynamicProjection
	i localProjectionIntent
	f drive.File
}

func (s streamedProjectionSource) Download(_ context.Context, f drive.File) (io.ReadCloser, error) {
	if f.ID != s.f.ID || f.SHA256 != s.i.Mutation.SHA256 || f.Size == nil || *f.Size != s.i.Mutation.Size {
		return nil, drive.ErrRemoteChanged
	}
	return s.p.openPayload(s.i)
}
func (p *dynamicProjection) intentSource(i localProjectionIntent, f drive.File) (drive.Source, error) {
	if i.Payload == "" {
		return verifiedBytes{f, i.Data}, nil
	}
	if !validProjectionPayload(i.Payload) {
		return nil, errors.New("invalid snapshot path")
	}
	return streamedProjectionSource{p, i, f}, nil
}

// Cache.Open already verified the entire immutable managed blob. Transfer
// aligned ranges in bounded buffers; never expose an incomplete download.
func (p *treeProvider) streamHydration(ctx context.Context, file *os.File, f drive.File, id string, op operationInfo, params *fetchParams) bool {
	if f.Size == nil || *f.Size <= 0 {
		return false
	}
	size := *f.Size
	start := params.RequiredOffset
	end := size
	if start < 0 || start >= size || params.RequiredLength == 0 {
		return false
	}
	if params.RequiredLength > 0 && params.RequiredLength < size-start {
		end = start + params.RequiredLength
	}
	start = start / 4096 * 4096
	if end < size {
		end = (end + 4095) / 4096 * 4096
		if end > size {
			end = size
		}
	}
	for off := start; off < end; {
		if ctx.Err() != nil {
			p.fail(ctx.Err())
			return false
		}
		n := int64(4 << 20)
		if n > end-off {
			n = end - off
		}
		data := make([]byte, int(n))
		got, e := file.ReadAt(data, off)
		if e != nil || int64(got) != n {
			p.fail(errors.New("streamed hydration read failed"))
			return false
		}
		p.mu.Lock()
		current := p.byID[id]
		blocked := p.blockHydration.Load() || p.blocked[id] || current.SHA256 != f.SHA256
		p.mu.Unlock()
		if blocked {
			p.fail(errors.New("streamed hydration fenced"))
			return false
		}
		tr := transferParams{Size: uint32(unsafe.Sizeof(transferParams{})), Offset: off, Length: n, Buffer: unsafe.Pointer(&data[0])}
		r, _, _ := execute.Call(uintptr(unsafe.Pointer(&op)), uintptr(unsafe.Pointer(&tr)))
		runtime.KeepAlive(data)
		if e = hresult("streamed placeholder hydration", r); e != nil {
			p.fail(e)
			return false
		}
		off += n
	}
	return true
}
