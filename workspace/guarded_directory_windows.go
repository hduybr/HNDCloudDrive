//go:build windows

package workspace

// LockGuardedNTFSDirectory returns the pinned path and identity of an existing
// fixed, non-reparse NTFS directory. Its ancestors cannot be renamed by an
// ordinary local process while release is held. This is only for private QA
// state, not for securing a directory controlled by another principal.
func LockGuardedNTFSDirectory(path string) (canonical, key string, release func(), err error) {
	d, err := openGuardedDir(path)
	if err != nil {
		return "", "", nil, err
	}
	return d.path, d.key, d.close, nil
}
