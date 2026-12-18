//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"hnd/clouddrive/drive"
)

type TreeReport struct {
	CloudFolder, LocalFixture                                                                string
	Files, Directories, Escaped, Unsupported                                                 int
	Bytes, OnlineFetches, RemoteDownloads, OfflineFetches                                    int64
	PlanMillis, RegisterMillis, OnlineReadMillis, OfflineReadMillis                          int64
	ListedWithoutDownloads, VerifiedOnline, DisconnectedRead, ReopenedCache, VerifiedOffline bool
}
type countedSource struct {
	src   drive.Source
	count atomic.Int64
}

func (s *countedSource) Download(ctx context.Context, f drive.File) (io.ReadCloser, error) {
	s.count.Add(1)
	return s.src.Download(ctx, f)
}

func CheckLiveTree(ctx context.Context, client *drive.Client) (out TreeReport, err error) {
	folder, want, err := client.CreatePreviewTreeFixture(ctx)
	out.CloudFolder = folder.Name
	if err != nil {
		return out, err
	}
	start := time.Now()
	plan, err := drive.PlanPreviewTree(ctx, client, folder.ID)
	if err != nil {
		return out, err
	}
	out.PlanMillis = time.Since(start).Milliseconds()
	out.Unsupported = plan.Unsupported
	for _, entry := range plan.Entries {
		if entry.Directory {
			out.Directories++
			continue
		}
		expected, ok := want[entry.File.ID]
		if !ok || expected != entry.File.SHA256 || entry.File.Size == nil {
			return out, errors.New("unexpected fixture tree metadata")
		}
		out.Files++
		out.Bytes += *entry.File.Size
		if strings.HasPrefix(entry.Path[len(entry.Path)-1], "~hnd-") {
			out.Escaped++
		}
	}
	if out.Files != 4 || out.Directories != 1 || out.Escaped != 3 || out.Unsupported != 0 {
		return out, errors.New("fixture tree not fully visible")
	}
	dir, err := os.MkdirTemp("", "hnd-native-tree-")
	if err != nil {
		return out, err
	}
	out.LocalFixture = dir
	cachePath := filepath.Join(dir, "cache")
	cache, err := drive.OpenCache(cachePath)
	if err != nil {
		return out, err
	}
	root := filepath.Join(dir, "online")
	if err = os.Mkdir(root, 0700); err != nil {
		return out, err
	}
	source := &countedSource{src: client}
	start = time.Now()
	fs, err := RegisterPreviewTree(root, plan, cache, source)
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, fs.Close()) }()
	out.RegisterMillis = time.Since(start).Milliseconds()
	// Directory enumeration must not fetch payloads.
	if err = filepath.WalkDir(root, func(path string, d os.DirEntry, e error) error { return e }); err != nil {
		return out, err
	}
	if fs.Fetches() != 0 || source.count.Load() != 0 {
		return out, errors.New("directory listing fetched file content")
	}
	out.ListedWithoutDownloads = true
	verify := func(root string, p drive.TreePlan) error {
		for _, entry := range p.Entries {
			if e := ctx.Err(); e != nil {
				return e
			}
			path := filepath.Join(append([]string{root}, entry.Path...)...)
			if entry.Directory {
				st, e := os.Stat(path)
				if e != nil || !st.IsDir() {
					return errors.New("nested directory unavailable")
				}
				continue
			}
			b, e := os.ReadFile(path)
			if e != nil {
				return e
			}
			digest := sha256.Sum256(b)
			if hex.EncodeToString(digest[:]) != want[entry.File.ID] {
				return errors.New("native read checksum mismatch")
			}
		}
		return nil
	}
	start = time.Now()
	if err = verify(root, plan); err != nil {
		return out, errors.Join(err, fs.FetchError())
	}
	out.OnlineReadMillis = time.Since(start).Milliseconds()
	out.OnlineFetches = fs.Fetches()
	out.RemoteDownloads = source.count.Load()
	if out.RemoteDownloads != int64(out.Files) || out.OnlineFetches < int64(out.Files) || fs.FetchError() != nil {
		return out, errors.New("unexpected online hydration counts")
	}
	out.VerifiedOnline = true
	if err = fs.Disconnect(); err != nil {
		return out, err
	}
	if err = verify(root, plan); err != nil {
		return out, err
	}
	out.DisconnectedRead = true
	if err = fs.Close(); err != nil {
		return out, err
	}
	// Reopen an independent local root and the on-disk cache. This is a
	// provider restart simulation with no network source, not a machine reboot.
	raw, err := json.Marshal(plan)
	if err != nil {
		return out, err
	}
	if err = os.WriteFile(filepath.Join(dir, "plan.json"), raw, 0600); err != nil {
		return out, err
	}
	raw, err = os.ReadFile(filepath.Join(dir, "plan.json"))
	if err != nil {
		return out, err
	}
	var restored drive.TreePlan
	if err = json.Unmarshal(raw, &restored); err != nil {
		return out, err
	}
	cache, err = drive.OpenCache(cachePath)
	if err != nil {
		return out, err
	}
	out.ReopenedCache = true
	offlineRoot := filepath.Join(dir, "offline")
	if err = os.Mkdir(offlineRoot, 0700); err != nil {
		return out, err
	}
	offline, err := RegisterPreviewTree(offlineRoot, restored, cache, nil)
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, offline.Close()) }()
	offline.SetOffline(true)
	start = time.Now()
	if err = verify(offlineRoot, restored); err != nil {
		return out, errors.Join(err, offline.FetchError())
	}
	out.OfflineReadMillis = time.Since(start).Milliseconds()
	out.OfflineFetches = offline.Fetches()
	if out.OfflineFetches < int64(out.Files) || offline.FetchError() != nil {
		return out, errors.New("offline hydration not confirmed")
	}
	out.VerifiedOffline = true
	return out, nil
}
