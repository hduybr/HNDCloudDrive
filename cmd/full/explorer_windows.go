//go:build windows && amd64

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"
)

type driveLinkItem struct{ ID, Name, MimeType, WebViewLink string }

const folderMIME = "application/vnd.google-apps.folder"

func explorerPath(command, raw string) (string, error) {
	path, ok := strings.CutSuffix(raw, "#")
	if !ok || len(path) < 3 || path[0] < 'E' || path[0] > 'Z' || path[1:3] != ":\\" || strings.ContainsAny(path[3:], "/:\x00\r\n") || path != filepath.Clean(path) {
		return "", errMount
	}
	switch command {
	case "--explorer-add":
		if len(path) != 3 {
			return "", errMount
		}
	case "--explorer-copy", "--explorer-share", "--explorer-pin", "--explorer-release":
		if len(path) == 3 {
			return "", errMount
		}
	default:
		return "", errMount
	}
	return path, nil
}
func driveLiteral(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, "\\", "\\\\"), "'", "\\'") + "'"
}
func lookupDriveItem(ctx context.Context, a *auth.FullAccount, parent, name string) (driveLinkItem, error) {
	var bad driveLinkItem
	query := "trashed = false and " + driveLiteral(parent) + " in parents and name = " + driveLiteral(name)
	if strings.HasSuffix(strings.ToLower(name), ".url") {
		query = "trashed = false and " + driveLiteral(parent) + " in parents and (name = " + driveLiteral(name) + " or name = " + driveLiteral(name[:len(name)-4]) + ")"
	}
	q := url.Values{"q": {query}, "fields": {"nextPageToken,incompleteSearch,files(id,name,mimeType,webViewLink)"}, "pageSize": {"2"}, "spaces": {"drive"}}
	req, err := http.NewRequestWithContext(ctx, "GET", "https://www.googleapis.com/drive/v3/files?"+q.Encode(), nil)
	if err != nil {
		return bad, err
	}
	a.Token.SetAuthHeader(req)
	cl := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return errMount }}
	resp, err := cl.Do(req)
	if err != nil {
		return bad, err
	}
	defer resp.Body.Close()
	var page struct {
		Files            []driveLinkItem
		NextPageToken    string
		IncompleteSearch bool
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&page) != nil || page.IncompleteSearch || page.NextPageToken != "" || len(page.Files) != 1 {
		return bad, errMount
	}
	item := page.Files[0]
	if item.ID == "" || item.MimeType == "application/vnd.google-apps.shortcut" {
		return bad, errMount
	}
	if item.Name != name && !(strings.HasPrefix(item.MimeType, "application/vnd.google-apps.") && item.MimeType != folderMIME && item.Name+".url" == name) {
		return bad, errMount
	}
	return item, nil
}
func validViewLink(link string) bool {
	u, e := url.Parse(link)
	if e != nil || u.Scheme != "https" || u.User != nil || strings.ContainsAny(link, "\r\n\x00") {
		return false
	}
	switch u.Host {
	case "drive.google.com", "docs.google.com", "sheets.google.com", "slides.google.com", "forms.google.com":
		return true
	}
	return false
}
func resolveLink(ctx context.Context, a *auth.FullAccount, path string) (string, error) {
	info, e := os.Stat(path)
	if e != nil {
		return "", errMount
	}
	parent := "root"
	parts := strings.Split(path[3:], "\\")
	for i, name := range parts {
		item, e := lookupDriveItem(ctx, a, parent, name)
		if e != nil {
			return "", e
		}
		if i == len(parts)-1 {
			if info.IsDir() != (item.MimeType == folderMIME) || !validViewLink(item.WebViewLink) {
				return "", errMount
			}
			return item.WebViewLink, nil
		}
		if item.MimeType != folderMIME {
			return "", errMount
		}
		parent = item.ID
	}
	return "", errMount
}
func copyViewLink(link string) error {
	if !validViewLink(link) && !validOneLink(link) {
		return errMount
	}
	system, e := windows.GetSystemDirectory()
	if e != nil {
		return e
	}
	var buf bytes.Buffer
	if e = binary.Write(&buf, binary.LittleEndian, utf16.Encode([]rune(link))); e != nil {
		return e
	}
	cmd := exec.Command(filepath.Join(system, "clip.exe"))
	cmd.Stdin = &buf
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	return cmd.Run()
}
func explorerCommand(command, raw string) error {
	path, e := explorerPath(command, raw)
	if e != nil {
		return e
	}
	add := command == "--explorer-add"
	key := wincloud.ExplorerCheck(path[0], add)
	if key == 0 {
		return errMount
	}
	if add {
		return nil
	}
	aa, e := auth.FullAccounts()
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	for _, a := range aa {
		if a.Letter != path[:1] || wincloud.ExplorerAccount(a.Email) != key {
			continue
		}
		if command == "--explorer-pin" || command == "--explorer-release" {
			rel := path[3:]
			check := func() bool { return wincloud.ExplorerQuickCheck(path[0]) == wincloud.ExplorerAccount(a.Key()) }
			if !validQuick(rel) || !check() {
				return errUnsafe
			}
			q, e := quickRoot(a)
			if e != nil {
				return e
			}
			if q.bufferedEdits() {
				return errEditing
			}
			if command == "--explorer-release" {
				return q.release(rel)
			}
			return q.copyChecked(rel, path, true, check)
		}
		if refreshAccount(ctx, a) != nil || wincloud.ExplorerAccount(a.Email) != key {
			return errMount
		}
		var link string
		if a.IsDropbox() {
			link, e = dropboxLink(ctx, a, path, command == "--explorer-copy")
		} else if a.IsOneDrive() {
			link, e = oneLink(ctx, a, path)
		} else {
			link, e = resolveLink(ctx, a, path)
		}
		if e != nil || wincloud.ExplorerCheck(path[0], false) != key {
			return errMount
		}
		if command == "--explorer-copy" {
			return copyViewLink(link)
		}
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		return launch(link)
	}
	return errMount
}
