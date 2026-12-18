//go:build windows && amd64

package wincloud

// notifyPersonalLocalClose performs no disk or network I/O. The sync worker
// snapshots local changes outside CFAPI callbacks. A one-slot channel coalesces
// bursty file-close notifications without blocking application file handles.
func notifyPersonalLocalClose(wake chan struct{}) {
	if wake == nil {
		return
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}
