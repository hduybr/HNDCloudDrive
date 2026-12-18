//go:build windows && amd64

package wincloud

import (
	"fmt"
	"strings"
)

// The worker publishes only filenames, never OAuth configuration, cached
// bytes, Drive IDs, or recovery tokens to the Windows notification menu.
func conflictPathsForDisplay(jobs []queuedProjection) string {
	const maxListed = 5
	const maxRunes = 76
	count := 0
	lines := make([]string, 0, maxListed+1)
	for _, job := range jobs {
		if job.Intent.HoldReason != "conflict" {
			continue
		}
		count++
		if count > maxListed {
			continue
		}
		path := job.Intent.Relative
		if path == "" {
			path = "(không xác định)"
		}
		path = strings.Map(func(r rune) rune {
			if r < 32 || r == 127 {
				return '?'
			}
			return r
		}, path)
		chars := []rune(path)
		if len(chars) > maxRunes {
			path = string(chars[:maxRunes-1]) + "…"
		}
		lines = append(lines, "• "+path)
	}
	if count > maxListed {
		lines = append(lines, fmt.Sprintf("… và %d mục khác", count-maxListed))
	}
	return strings.Join(lines, "\n")
}
