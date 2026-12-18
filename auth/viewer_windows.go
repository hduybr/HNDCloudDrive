//go:build windows

package auth

import (
	"errors"
	"golang.org/x/oauth2"
	"os"
	"path/filepath"
)

// The viewer has its own local DPAPI namespace. Never reuse client sessions
// created by the developer app, which may carry full Drive authority.
func viewerFiles() (string, string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", "", err
	}
	dir := filepath.Join(base, "HNDCloudDrive-Preview")
	return filepath.Join(dir, "desktop.dpapi"), filepath.Join(dir, "metadata.dpapi"), nil
}

func ImportViewerConfig(path string) error {
	target, _, err := viewerFiles()
	if err != nil {
		return err
	}
	if !filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 {
		return errors.New("choose a local drive")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
		return errors.New("local desktop JSON required")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	defer clear(data)
	if _, err = parseDesktopConfig(data); err != nil {
		return err
	}
	enc, err := protect(data, true)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = out.Write(enc)
	if err = errors.Join(err, out.Close()); err != nil {
		_ = os.Remove(target)
	}
	return err
}

func ViewerConfig() (oauth2.Config, *WindowsStore, error) {
	config, path, err := viewerFiles()
	if err != nil {
		return oauth2.Config{}, nil, err
	}
	enc, err := os.ReadFile(config)
	if err != nil {
		return oauth2.Config{}, nil, err
	}
	data, err := protect(enc, false)
	if err != nil {
		return oauth2.Config{}, nil, err
	}
	defer clear(data)
	cfg, err := parseDesktopConfig(data)
	if err != nil {
		return oauth2.Config{}, nil, err
	}
	cfg.Scopes = []string{MetadataScope}
	return cfg, &WindowsStore{path: path, clientID: "viewer:" + cfg.ClientID}, nil
}

// ForgetViewer removes only the preview's local copies, not the original
// OAuth file or Google account grant.
func ForgetViewer() error {
	config, path, err := viewerFiles()
	if err != nil {
		return err
	}
	for _, file := range []string{path, config} {
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
