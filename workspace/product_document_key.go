package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"unicode"
)

var ErrProductDocumentName = errors.New("unsafe product workspace filename")

// ProductDocumentKey is shared by remote indexing and the local scanner.
// Use precomposed Vietnamese letters only. No combining marks, path
// separators or compatibility characters. Preserve the old ASCII keys.
// The byte limit also bounds the UTF-8 Drive appProperties value.
func ProductDocumentKey(s string) (string, error) {
	if len(s) == 0 || len(s) > 100 || strings.HasSuffix(s, " ") || strings.HasSuffix(s, ".") {
		return "", ErrProductDocumentName
	}
	const vn = "àáảãạăằắẳẵặâầấẩẫậđèéẻẽẹêềếểễệìíỉĩịòóỏõọôồốổỗộơờớởỡợùúủũụưừứửữựỳýỷỹỵ"
	for pos, ch := range s {
		if ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || strings.ContainsRune(vn, unicode.ToLower(ch)) {
			continue
		}
		if pos == 0 || !strings.ContainsRune(" ._-", ch) {
			return "", ErrProductDocumentName
		}
	}
	base, _, _ := strings.Cut(strings.ToUpper(s), ".")
	base = strings.TrimRight(base, " ")
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return "", ErrProductDocumentName
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '0' && base[3] <= '9' {
		return "", ErrProductDocumentName
	}
	h := sha256.Sum256([]byte("hnd-product-document-v1\x00" + strings.ToLower(s)))
	return hex.EncodeToString(h[:]), nil
}

// ProductTransientName identifies well-known editor/browser artifacts, not
// arbitrary names containing one of these strings.
func ProductTransientName(name string) bool {
	if strings.HasPrefix(name, "~$") {
		return true
	}
	lower := strings.ToLower(name)
	for _, ext := range []string{".tmp", ".temp", ".part", ".crdownload"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}
