//go:build windows && amd64

package wincloud

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"hnd/clouddrive/drive"
)

type ProviderCapacity struct {
	Provider           string
	Account            string
	UsageBytes         int64
	LimitBytes         int64
	UnlimitedOrUnknown bool
	UsedInDrive        int64
	Display            string
}

func quotaAccountName(q drive.AccountQuota) string {
	if strings.Contains(q.Email, "@") && len(q.Email) <= 180 {
		for _, r := range q.Email {
			if r < 32 || r == 127 {
				return "Tài khoản Google"
			}
		}
		return q.Email
	}
	if q.DisplayName != "" && utf8.RuneCountInString(q.DisplayName) <= 64 {
		for _, r := range q.DisplayName {
			if r < 32 || r == 127 {
				return "Tài khoản Google"
			}
		}
		return q.DisplayName
	}
	return "Tài khoản Google"
}

// Match the common Windows/Google-plan display convention: 15 GiB supplied
// by the Google API appears as 15.0 GB in Explorer. Calculations always use
// authoritative raw bytes, never the rounded text.
func prettyQuotaBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	size := float64(n)
	unit := "B"
	for _, next := range []string{"KB", "MB", "GB", "TB", "PB"} {
		if size < 1024 {
			break
		}
		size /= 1024
		unit = next
	}
	if unit == "B" {
		return fmt.Sprintf("%d B", n)
	}
	if math.IsNaN(size) || math.IsInf(size, 0) {
		return "N/A"
	}
	return fmt.Sprintf("%.1f %s", size, unit)
}
func personalCapacity(q drive.AccountQuota) ProviderCapacity {
	out := ProviderCapacity{Provider: "Google Drive", Account: quotaAccountName(q), UsageBytes: q.Usage, UsedInDrive: q.DriveUsage}
	used := prettyQuotaBytes(q.Usage)
	inDrive := prettyQuotaBytes(q.DriveUsage)
	if q.Limit == nil {
		out.UnlimitedOrUnknown = true
		out.Display = fmt.Sprintf("Đã dùng Google: %s · hạn mức không được công bố\nRiêng Drive: %s", used, inDrive)
		return out
	}
	out.LimitBytes = *q.Limit
	rest := *q.Limit - q.Usage
	if rest < 0 {
		rest = 0
	}
	out.Display = fmt.Sprintf("Tổng hạn mức Google: %s\nĐã sử dụng (Drive, Gmail, Ảnh): %s\nCòn trống: %s\nRiêng Drive đã dùng: %s",
		prettyQuotaBytes(*q.Limit), used, prettyQuotaBytes(rest), inDrive)
	return out
}
