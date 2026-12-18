//go:build windows && amd64

package wincloud

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

var ErrPersonalLocalUnsynced = errors.New("My Drive has local changes not uploaded to Google; original files preserved")

// auditPersonalView is intentionally read-only. Before joining an existing
// viewing-only Cloud Files root, verify its exact applied catalog and refuse
// to silently overlook locally created/modified files. It never deletes,
// adopts, hydrates, uploads or moves anything.
//
// The warning is intentionally loud: in the viewing-only edition a local
// file that is not a known pristine placeholder is NOT backed up to Google.
func auditPersonalView(p *dynamicProjection) error {
	if p == nil || p.fs == nil || p.fs.path == "" {
		return errors.New("personal view not connected")
	}
	root := filepath.Clean(p.fs.path)
	trusted := map[string]bool{strings.ToLower(root): true}
	for id, node := range p.state.Applied.Nodes {
		full, e := projectionPath(root, p.state.Applied, id)
		if e != nil {
			return fmt.Errorf("%w: untrusted catalog path", ErrPersonalLocalUnsynced)
		}
		trusted[strings.ToLower(filepath.Clean(full))] = true
		info, e := p.inspect(full, node, false)
		if e != nil {
			return fmt.Errorf("%w: changed placeholder", ErrPersonalLocalUnsynced)
		}
		if !info.directory && info.dirty {
			return fmt.Errorf("%w: an edited file exists", ErrPersonalLocalUnsynced)
		}
	}
	return filepath.WalkDir(root, func(full string, entry fs.DirEntry, e error) error {
		if e != nil {
			return fmt.Errorf("%w: cannot inspect local entry", ErrPersonalLocalUnsynced)
		}
		key := strings.ToLower(filepath.Clean(full))
		if !trusted[key] {
			// Even an empty user-created file must be flagged. Do not
			// treat its presence as permission to create or delete in Google.
			return fmt.Errorf("%w: unknown local entry", ErrPersonalLocalUnsynced)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: unexpected symlink", ErrPersonalLocalUnsynced)
		}
		return nil
	})
}
