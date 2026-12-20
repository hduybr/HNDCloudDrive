package workspace

import (
	"strings"
	"testing"
)

func TestVietnameseProductKey(t *testing.T) {
	a, e := ProductDocumentKey("Đề kiểm tra Học kỳ I.xlsx")
	b, f := ProductDocumentKey("ĐỀ KIỂM TRA HỌC KỲ I.XLSX")
	c, g := ProductDocumentKey("De kiem tra Hoc ky I.xlsx")
	if e != nil || f != nil || g != nil || a != b || a == c {
		t.Fatal("case or accent handling")
	}
	for _, bad := range []string{"bai\u0300.txt", "x\u202e.txt", "a／b.txt", "Đề.txt:ads", "đề..\\tệp.txt", "COM¹.txt", strings.Repeat("ệ", 34) + ".txt"} {
		if _, err := ProductDocumentKey(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
