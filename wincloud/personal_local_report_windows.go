//go:build windows && amd64

package wincloud

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ListPersonalLocalDifferences produces an on-demand, local-only inventory
// of entries that are absent from the last applied cloud catalog or whose
// registered placeholders were changed locally. It reads metadata only;
// it neither hydrates file content nor sends names to the network.
func ListPersonalLocalDifferences(p *dynamicProjection) ([]string, error) {
	if p == nil || p.fs == nil {
		return nil, errors.New("no personal viewing root")
	}
	root := filepath.Clean(p.fs.path)
	trusted := map[string]bool{strings.ToLower(root): true}
	notes := make([]string, 0)
	for id, node := range p.state.Applied.Nodes {
		full, e := projectionPath(root, p.state.Applied, id)
		if e != nil {
			return nil, fmt.Errorf("%w: invalid projected path", ErrPersonalLocalUnsynced)
		}
		trusted[strings.ToLower(filepath.Clean(full))] = true
		ninfo, e := p.inspect(full, node, false)
		if e != nil || (!ninfo.directory && ninfo.dirty) {
			rel, relativeErr := filepath.Rel(root, full)
			if relativeErr != nil {
				return nil, relativeErr
			}
			notes = append(notes, "Đã chỉnh sửa hoặc không thể xác minh: "+rel)
		}
	}
	e := filepath.WalkDir(root, func(full string, item fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return errors.New("cannot inspect Google Drive local directory")
		}
		if !trusted[strings.ToLower(filepath.Clean(full))] {
			rel, relativeErr := filepath.Rel(root, full)
			if relativeErr != nil {
				return relativeErr
			}
			kind := "Tệp chưa có trong danh mục: "
			if item.IsDir() {
				kind = "Thư mục chưa có trong danh mục: "
			}
			notes = append(notes, kind+rel)
		}
		if len(notes) > 2000 {
			return errors.New("local discrepancy inventory exceeded the safe 2000-entry limit")
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	sort.Strings(notes)
	return notes, nil
}

// CreatePersonalLocalReport writes only to the current user's local
// diagnostics directory. File names and relative paths never appear in
// cloud API calls or remote diagnostic reports.
func CreatePersonalLocalReport(p *dynamicProjection) (string, int, error) {
	items, e := ListPersonalLocalDifferences(p)
	if e != nil {
		return "", 0, e
	}
	root, e := os.UserCacheDir()
	if e != nil {
		return "", 0, e
	}
	dir := filepath.Join(root, "HNDCloudDrive", "diagnostics")
	if e = os.MkdirAll(dir, 0700); e != nil {
		return "", 0, e
	}
	if e = privateDir(dir); e != nil {
		return "", 0, e
	}
	file, e := os.CreateTemp(dir, "MyDrive-local-unsynced-*.txt")
	if e != nil {
		return "", 0, e
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(file.Name())
		}
	}()
	var b strings.Builder
	b.WriteString("\ufeffHND CloudDrive — báo cáo dữ liệu cục bộ chưa đồng bộ\r\n")
	b.WriteString("Được tạo: " + time.Now().Format("2006-01-02 15:04:05") + "\r\n")
	b.WriteString("Không có thao tác tải lên, di chuyển hoặc xóa dữ liệu.\r\n")
	b.WriteString("Mỗi mục trong danh sách này cần được chủ sở hữu kiểm tra và tự sao lưu ngoài ổ Google chỉ xem.\r\n")
	b.WriteString(fmt.Sprintf("Số mục cần kiểm tra: %d\r\n\r\n", len(items)))
	if len(items) == 0 {
		b.WriteString("Không phát hiện mục cục bộ khác danh mục đã áp dụng.\r\n")
	}
	for _, entry := range items {
		b.WriteString(entry + "\r\n")
	}
	if _, e = file.WriteString(b.String()); e != nil {
		file.Close()
		return "", 0, e
	}
	if e = file.Sync(); e != nil {
		file.Close()
		return "", 0, e
	}
	if e = file.Close(); e != nil {
		return "", 0, e
	}
	keep = true
	return file.Name(), len(items), nil
}
