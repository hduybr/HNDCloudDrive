//go:build windows && amd64

package wincloud

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/drive"
)

var convertNative = dll.NewProc("CfConvertToPlaceholder")

type localProjectionIntent struct {
	Mutation      drive.NamespaceMutation
	Relative, Key string
	Data          []byte
	Ack           *drive.NamespaceNode
	HoldReason    string
	Payload       string
	MetadataOnly  bool // exact existing Google ID: rename without transferring bytes

	ConflictCopy *drive.NamespaceMutation
	ConflictAck  *drive.NamespaceNode
}
type projectionLocalInfo struct {
	Key, ID string
	Info    nativeInfo
	Data    []byte
	Digest  string
}

func localProjectionInfo(h windows.Handle, root uint64) (out projectionLocalInfo, err error) {
	var b windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &b); err != nil {
		return
	}
	out.Key = fmt.Sprintf("%08x:%08x%08x:%08x%08x", b.VolumeSerialNumber, b.FileIndexHigh, b.FileIndexLow, b.CreationTime.HighDateTime, b.CreationTime.LowDateTime)
	out.Info.directory = b.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	out.Info.size = int64(uint64(b.FileSizeHigh)<<32 | uint64(b.FileSizeLow))
	if !out.Info.directory && b.NumberOfLinks != 1 {
		return out, errProjectionDeferred
	}
	if b.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return out, nil
	}
	var data [1024]byte
	var n uint32
	r, _, _ := getPlaceholderInfo.Call(uintptr(h), 1, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), uintptr(unsafe.Pointer(&n)))
	if err = hresult("read local projection identity", r); err != nil {
		return
	}
	if n < 60 || n > uint32(len(data)) {
		return out, errProjectionDeferred
	}
	length := binary.LittleEndian.Uint32(data[56:60])
	if length == 0 || length > 512 || 60+length > n || binary.LittleEndian.Uint64(data[48:56]) != root {
		return out, errProjectionDeferred
	}
	id, _, ok := decodeNativeIdentity(string(data[60 : 60+length]))
	if !ok {
		return out, errProjectionDeferred
	}
	out.ID = id
	out.Info, err = inspectNativeHandle(h, id, root)
	return
}
func (p *dynamicProjection) openLocal(full string, write, content bool) (*os.File, projectionLocalInfo, error) {
	var out projectionLocalInfo
	path16, e := windows.UTF16PtrFromString(full)
	if e != nil {
		return nil, out, e
	}
	access, share := uint32(windows.FILE_READ_ATTRIBUTES), uint32(windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if content {
		access = windows.GENERIC_READ
		share = windows.FILE_SHARE_READ
	}
	if write {
		access = windows.GENERIC_READ | windows.GENERIC_WRITE
		share = 0
	}
	h, e := windows.CreateFile(path16, access, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if e != nil {
		return nil, out, e
	}
	f := os.NewFile(uintptr(h), full)
	if f == nil {
		windows.CloseHandle(h)
		return nil, out, errors.New("local projection handle unavailable")
	}
	out, e = localProjectionInfo(h, p.state.LocalRoot)
	if e != nil {
		f.Close()
		return nil, out, e
	}
	if (content || write) && !out.Info.directory {
		if out.Info.partial || out.Info.size < 0 || out.Info.size > projectionMaxBytes {
			f.Close()
			return nil, out, errProjectionDeferred
		}
		if out.Info.size > drive.PreviewMaxBytes {
			out.Digest, e = hashStableProjection(f, out.Info.size)
			if e != nil {
				f.Close()
				return nil, out, e
			}
			return f, out, nil
		}
		out.Data, e = io.ReadAll(io.LimitReader(f, drive.PreviewMaxBytes+1))
		if e != nil || int64(len(out.Data)) != out.Info.size {
			f.Close()
			return nil, out, errors.Join(e, errProjectionDeferred)
		}
	}
	return f, out, nil
}
func (p *dynamicProjection) localPath(i localProjectionIntent) (string, error) {
	m := i.Mutation
	if m.Parent != p.state.Applied.RootID {
		if n, ok := p.state.Applied.Nodes[m.Parent]; !ok || n.File.MimeType != drive.FolderMime {
			return "", errProjectionDeferred
		}
	}
	parent, e := projectionPath(p.fs.path, p.state.Applied, m.Parent)
	if e != nil {
		return "", e
	}
	if m.Name == "." || !filepath.IsLocal(m.Name) || filepath.Base(m.Name) != m.Name || strings.ContainsAny(m.Name, "/\\:\x00<>|\"?*") {
		return "", errProjectionDeferred
	}
	full := filepath.Join(parent, m.Name)
	rel, e := filepath.Rel(p.fs.path, full)
	if e != nil || rel != i.Relative || len([]rune(full)) > 240 {
		return "", errProjectionDeferred
	}
	if e = p.parents(p.state.Applied, m.Parent); e != nil {
		return "", e
	}
	return full, nil
}
func (p *dynamicProjection) localIntentPath() string {
	if p.intentPath != "" {
		return p.intentPath
	}
	return filepath.Join(filepath.Dir(p.file), "local-intent.json")
}
func (p *dynamicProjection) saveLocal(i localProjectionIntent) error {
	raw, e := json.Marshal(i)
	if e != nil {
		return e
	}
	if len(raw) > 24<<20 {
		return errors.New("local intent exceeds bounded snapshot policy")
	}
	path := p.localIntentPath()
	f, e := os.CreateTemp(filepath.Dir(path), ".local-intent-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(raw)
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
	b, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	return windows.MoveFileEx(a, b, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
func (p *dynamicProjection) loadLocal() (i localProjectionIntent, err error) {
	st, e := os.Lstat(p.localIntentPath())
	if e != nil {
		return i, e
	}
	if !st.Mode().IsRegular() || st.Size() > 24<<20 {
		return i, errors.New("invalid durable local intent")
	}
	raw, e := os.ReadFile(p.localIntentPath())
	if e != nil {
		return i, e
	}
	if e = json.Unmarshal(raw, &i); e != nil {
		return i, e
	}
	m := i.Mutation
	if i.Key == "" || i.Relative == "" || (m.Kind != "create" && m.Kind != "move" && m.Kind != "update") {
		return i, errors.New("invalid local intent")
	}
	if m.Directory {
		if m.Size != 0 || m.SHA256 != "" || len(i.Data) != 0 {
			return i, errors.New("invalid directory intent")
		}
	} else if i.MetadataOnly {
		if m.Kind != "move" || len(i.Data) != 0 || i.Payload != "" || m.Before.File.ID != m.ID ||
			m.Before.File.Size == nil || m.Before.File.SHA256 != m.SHA256 ||
			*m.Before.File.Size != m.Size || m.Size < 0 || m.Size > projectionMaxBytes {
			return i, errors.New("invalid metadata-only local rename journal")
		}
	} else if i.Payload != "" {
		if len(i.Data) != 0 || !validProjectionPayload(i.Payload) || m.Size <= drive.PreviewMaxBytes || m.Size > projectionMaxBytes {
			return i, errors.New("invalid streamed snapshot record")
		}
	} else if int64(len(i.Data)) != m.Size || namespaceHash(string(i.Data)) != m.SHA256 {
		return i, errors.New("durable local snapshot mismatch")
	}
	return i, nil
}

// Discover one actionable local change, parent before child. Clean
// unhydrated placeholders are metadata-only. Missing entries are retained
// (not implicit delete authorization). One durable intent is the queue
// head; additional edits stay on disk for the next event/recovery scan.
func (p *dynamicProjection) captureLocal() (bool, error) {
	if p.state.Pending != nil {
		return false, errors.New("remote projection transaction pending")
	}
	if _, e := p.loadLocal(); e == nil {
		return false, nil
	} else if !errors.Is(e, os.ErrNotExist) {
		return false, e
	}
	return p.captureLocalWith(nil, p.saveLocal)
}
func (p *dynamicProjection) captureLocalWith(skip map[string]bool, save func(localProjectionIntent) error) (bool, error) {
	if p.state.Pending != nil {
		return false, errors.New("remote projection transaction pending")
	}
	// Map exact enrolled local names once. A replacement regular file at an
	// existing placeholder path may be an Office/editor atomic save. Never
	// mistake that replacement for a new Drive file or new remote identity.
	priorPaths := make(map[string]drive.NamespaceNode, len(p.state.Applied.Nodes))
	for _, n := range p.state.Applied.Nodes {
		priorPaths[n.Parent+"\x00"+n.LocalName] = n
	}
	var walk func(string, string) (bool, error)
	walk = func(parent, dir string) (bool, error) {
		if e := p.parents(p.state.Applied, parent); e != nil {
			return false, e
		}
		items, e := os.ReadDir(dir)
		if e != nil {
			return false, e
		}
		for _, entry := range items {
			full := filepath.Join(dir, entry.Name())
			f, info, e := p.openLocal(full, false, false)
			if e != nil {
				if skip != nil && (errors.Is(e, errProjectionDeferred) || errors.Is(e, windows.ERROR_SHARING_VIOLATION) || errors.Is(e, os.ErrNotExist)) {
					continue
				}
				return false, e
			}
			f.Close()
			rel, e := filepath.Rel(p.fs.path, full)
			if e != nil {
				return false, e
			}
			if skip[info.Key] || skip["path:"+strings.ToLower(rel)] {
				continue
			}
			m := drive.NamespaceMutation{ID: info.ID, Parent: parent, Name: entry.Name(), Directory: info.Info.directory}
			if info.ID == "" {
				if before, exists := priorPaths[parent+"\x00"+entry.Name()]; exists {
					// Only exact ordinary-file replacements of originally portable
					// names can target the same existing Drive ID. Never adopt
					// directories, aliases or unfamiliar object types.
					if info.Info.directory || before.File.MimeType == drive.FolderMime || before.LocalName != before.File.Name || before.File.Size == nil || !eligibleProjection(before) {
						return false, errProjectionDeferred
					}
					st, e := entry.Info()
					if e != nil {
						return false, e
					}
					if time.Since(st.ModTime()) < 1200*time.Millisecond {
						// Avoid capturing an editor's intermediate atomic save.
						// Recovery polls retry after the file has settled.
						continue
					}
					m.Kind = "update"
					m.ID = before.File.ID
					m.Before = before
					m.Name = before.File.Name
				} else {
					m.Kind = "create"
				}
			} else {
				before, ok := p.state.Applied.Nodes[info.ID]
				if !ok || info.Info.directory != (before.File.MimeType == drive.FolderMime) {
					return false, errProjectionDeferred
				}
				m.Before = before
				if before.Parent != parent || before.LocalName != m.Name {
					if before.LocalName != before.File.Name {
						return false, errProjectionDeferred
					}
					old, e := projectionPath(p.fs.path, p.state.Applied, info.ID)
					if e != nil {
						return false, e
					}
					if strings.EqualFold(old, full) {
						return false, errProjectionDeferred
					}
					if exists, e := pathExists(old); e != nil || exists {
						return false, errors.Join(e, errProjectionDeferred)
					}
					m.Kind = "move"
				} else if !info.Info.directory && (info.Info.dirty || before.File.Size == nil || info.Info.size != *before.File.Size) {
					m.Kind = "update"
					m.Name = before.File.Name
				}
			}
			if m.Kind == "" {
				if info.Info.directory {
					if staged, e := walk(info.ID, full); e != nil || staged {
						return staged, e
					}
				}
				continue
			}
			var data []byte
			var payload string
			if !m.Directory && m.Kind == "move" && info.ID == m.Before.File.ID &&
				m.Before.File.Size != nil && info.Info.size == *m.Before.File.Size &&
				info.Info.stamp == m.Before.File.SHA256 &&
				(info.Info.partial && info.Info.onDisk == 0 || !info.Info.dirty) {
				m.Size = *m.Before.File.Size
				m.SHA256 = m.Before.File.SHA256
				intent := localProjectionIntent{Mutation: m, Relative: rel, Key: info.Key, MetadataOnly: true}
				if _, e = p.localPath(intent); e != nil {
					return false, e
				}
				if e = save(intent); e != nil {
					return false, e
				}
				return true, nil
			}
			if !m.Directory {
				if info.Info.partial || info.Info.size < 0 || info.Info.size > projectionMaxBytes || (info.Info.size > nativeCaptureLimit && p.largeStore == nil) {
					if skip != nil {
						continue
					}
					return false, errProjectionDeferred
				}
				held, stable, e := p.openLocal(full, false, true)
				if e != nil {
					if skip != nil && (errors.Is(e, errProjectionDeferred) || errors.Is(e, windows.ERROR_SHARING_VIOLATION) || errors.Is(e, os.ErrNotExist)) {
						continue
					}
					return false, e
				}
				if stable.Key != info.Key || stable.ID != info.ID {
					held.Close()
					return false, errProjectionDeferred
				}
				data = stable.Data
				m.Size = stable.Info.size
				m.SHA256 = stable.Digest
				if m.SHA256 == "" {
					m.SHA256 = namespaceHash(string(data))
				}
				if m.Kind == "move" && m.SHA256 != m.Before.File.SHA256 {
					held.Close()
					if skip != nil {
						continue
					}
					return false, errProjectionDeferred
				}
				if m.Kind == "update" && m.SHA256 == m.Before.File.SHA256 {
					held.Close()
					continue
				}
				if stable.Digest != "" {
					payload, e = p.capturePayload(held, m)
					held.Close()
					if errors.Is(e, errQueueFull) {
						return false, e
					}
					if e != nil {
						return false, e
					}
				} else {
					held.Close()
				}
				if info.ID != "" {
					p.fs.provider.mu.Lock()
					if p.fs.provider.blocked == nil {
						p.fs.provider.blocked = map[string]bool{}
					}
					p.fs.provider.blocked[info.ID] = true
					p.fs.provider.mu.Unlock()
				}
			}
			intent := localProjectionIntent{Mutation: m, Relative: rel, Key: info.Key, Data: data, Payload: payload}
			if _, e = p.localPath(intent); e != nil {
				return false, e
			}
			if e = save(intent); e != nil {
				return false, e
			}
			return true, nil
		}
		return false, nil
	}
	return walk(p.state.Applied.RootID, p.fs.path)
}
func (p *dynamicProjection) matchLocal(i localProjectionIntent, info projectionLocalInfo) bool {
	m := i.Mutation
	if info.Key != i.Key || info.Info.directory != m.Directory {
		return false
	}
	if info.ID != "" && info.ID != m.ID {
		return false
	}
	if m.Kind != "create" && info.ID != m.ID {
		// A same-path atomic replacement is an ordinary NTFS file; its
		// previously enrolled cloud ID is saved with the durable baseline.
		if m.Kind != "update" || info.ID != "" || m.Directory || m.Before.File.ID != m.ID || m.Before.Parent != m.Parent || m.Before.File.Name != m.Name || m.Before.LocalName != m.Name {
			return false
		}
	}
	if i.MetadataOnly {
		return m.Kind == "move" && !m.Directory && info.ID == m.ID &&
			info.Info.size == m.Size && info.Info.stamp == m.SHA256 &&
			(info.Info.partial && info.Info.onDisk == 0 || !info.Info.dirty)
	}
	if m.Directory {
		return true
	}
	if i.Payload != "" {
		return info.Info.size == m.Size && info.Digest == m.SHA256
	}
	return int64(len(info.Data)) == m.Size && namespaceHash(string(info.Data)) == m.SHA256
}

// Apply a persisted intent, reserving a Drive ID durably before creation.
// The local file is not locked while network I/O runs. After remote
// acknowledgement it must still be the same NTFS object and exact bytes.
// Conversion/identity updates do not dehydrate or replace local data.
func (p *dynamicProjection) applyLocal(ctx context.Context, scope *drive.MutationScope, replay bool) (drive.NamespaceNode, error) {
	i, e := p.loadLocal()
	if e != nil {
		return drive.NamespaceNode{}, e
	}
	if scope.Root.ID != p.state.Applied.RootID {
		return drive.NamespaceNode{}, errors.New("writer root mismatch")
	}
	full, e := p.localPath(i)
	if e != nil {
		return drive.NamespaceNode{}, e
	}
	f, info, e := p.openLocal(full, false, !i.MetadataOnly)
	if e != nil {
		return drive.NamespaceNode{}, e
	}
	f.Close()
	if !p.matchLocal(i, info) {
		return drive.NamespaceNode{}, errProjectionDeferred
	}
	m := i.Mutation
	if m.Kind == "create" && m.ID == "" {
		m.ID, e = scope.Reserve(ctx)
		if e != nil {
			return drive.NamespaceNode{}, e
		}
		if p.reserveCheckpoint != nil {
			if e = p.reserveCheckpoint(scope); e != nil {
				return drive.NamespaceNode{}, e
			}
		}
		i.Mutation = m
		if e = p.saveLocal(i); e != nil {
			return drive.NamespaceNode{}, e
		}
	}
	node, e := p.applyMutation(ctx, scope, i)
	if e != nil {
		return drive.NamespaceNode{}, e
	}
	if replay {
		again, e := p.applyMutation(ctx, scope, i)
		if e != nil || again.File.ID != node.File.ID || again.File.SHA256 != node.File.SHA256 || again.Parent != node.Parent {
			return drive.NamespaceNode{}, errors.Join(e, errors.New("mutation replay mismatch"))
		}
		node = again
	}
	i.Ack = &node
	if e = p.saveLocal(i); e != nil {
		return drive.NamespaceNode{}, e
	}
	next := copyProjection(p.state.Applied)
	next.Nodes[node.File.ID] = node
	if e = next.Validate(drive.DefaultNamespaceLimits()); e != nil {
		return drive.NamespaceNode{}, e
	}
	if i.MetadataOnly {
		return p.commitMetadataOnlyMove(i, node, next, full)
	}
	if !m.Directory {
		src, e := p.intentSource(i, node.File)
		if e != nil {
			return drive.NamespaceNode{}, e
		}
		cached, e := p.openManaged(ctx, node.File, src)
		if e != nil {
			return drive.NamespaceNode{}, e
		}
		cached.Close()
	}
	// Local ack happens under exclusive handle; never mark newer bytes
	// in sync based on an older snapshot.
	f, info, e = p.openLocal(full, true, true)
	if e != nil {
		return drive.NamespaceNode{}, e
	}
	defer f.Close()
	if !p.matchLocal(i, info) {
		return drive.NamespaceNode{}, errProjectionDeferred
	}
	identity := []byte(node.File.ID)
	if !m.Directory {
		identity = []byte(encodeNativeIdentity(node.File))
	}
	provider := p.fs.provider
	provider.mu.Lock()
	if provider.blocked == nil {
		provider.blocked = map[string]bool{}
	}
	if !m.Directory {
		provider.blocked[node.File.ID] = true
		provider.byID[node.File.ID] = node.File
	}
	provider.mu.Unlock()
	var result uintptr
	if info.ID == "" {
		result, _, _ = convertNative.Call(f.Fd(), uintptr(unsafe.Pointer(&identity[0])), uintptr(len(identity)), 1, 0, 0)
	} else if m.Directory {
		result, _, _ = setNativeInSync.Call(f.Fd(), 1, 0, 0)
	} else {
		result, _, _ = updatePlaceholder.Call(f.Fd(), 0, uintptr(unsafe.Pointer(&identity[0])), uintptr(len(identity)), 0, 0, 2, 0, 0)
	}
	runtime.KeepAlive(identity)
	if e = hresult("commit local projection identity", result); e != nil {
		return drive.NamespaceNode{}, e
	}
	checked, e := inspectNativeHandle(windows.Handle(f.Fd()), node.File.ID, p.state.LocalRoot)
	if e != nil || checked.directory != m.Directory || (!m.Directory && (checked.dirty || checked.stamp != node.File.SHA256 || checked.size != m.Size)) {
		return drive.NamespaceNode{}, errors.Join(e, errors.New("local mutation ack not verified"))
	}
	state := p.state
	state.Applied = next
	if e = p.save(state); e != nil {
		return drive.NamespaceNode{}, e
	}
	provider.mu.Lock()
	delete(provider.blocked, node.File.ID)
	provider.mu.Unlock()
	if e = os.Remove(p.localIntentPath()); e != nil {
		return drive.NamespaceNode{}, e
	}
	// Completed session credentials are no longer needed. If removal fails,
	// the sealed session is retained; it cannot authorize another job ID.
	if m.Size > nativeCaptureLimit {
		_ = os.Remove(p.localIntentPath() + ".session.dpapi")
	}
	if i.Payload != "" {
		_ = os.Remove(filepath.Join(filepath.Dir(p.file), "local-queue", i.Payload))
	}
	return node, nil
}
