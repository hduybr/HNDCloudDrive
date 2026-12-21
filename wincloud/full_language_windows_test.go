//go:build windows && amd64

package wincloud

import (
	"strings"
	"testing"
)

func TestFullLanguageMenu(t *testing.T) {
	for i, title := range []string{"Ngôn ngữ", "Language", "语言", "言語", "언어"} {
		f := &fullWindow{lang: i}
		f.languageMenu()
		if f.menu.title != title || len(f.menu.entries) != 5 || f.focus != menuID+i {
			t.Fatal(i)
		}
		if f.tr("QA资料-đồng bộ.txt") != "QA资料-đồng bộ.txt" {
			t.Fatal("user text changed")
		}
		if i != 0 {
			for _, status := range []string{"Đang tải lên 12 tệp", "Đang gắn ổ Y: …"} {
				if f.localStatus(status) == status || !strings.Contains(f.localStatus(status), strings.Fields(status)[3]) {
					t.Errorf("%q -> %q", status, f.localStatus(status))
				}
			}
		}
	}
}

func TestFullTranslationFormats(t *testing.T) {
	for key, values := range translations {
		for _, value := range values {
			if value == "" || strings.Count(key, "%d") != strings.Count(value, "%d") || strings.Count(key, "%s") != strings.Count(value, "%s") {
				t.Errorf("%q -> %q", key, value)
			}
		}
	}
}
