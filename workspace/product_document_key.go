package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

var ErrProductDocumentName = errors.New("unsafe product workspace filename")

// ProductDocumentKey is shared by remote indexing and the local scanner.
// Initial scope is flat Win32 ASCII basenames; it never normalizes arbitrary
// remote paths or chooses among Unicode/external aliases.
func ProductDocumentKey(s string) (string, error) {
	alnum := func(ch byte) bool { return ch >= '0' && ch <= '9' || ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' }
	if len(s) == 0 || len(s) > 100 || !alnum(s[0]) || strings.HasSuffix(s, " ") || strings.HasSuffix(s, ".") {
		return "", ErrProductDocumentName
	}
	for i := 1; i < len(s); i++ {
		ch := s[i]
		if !alnum(ch) && !strings.ContainsRune(" ._-", rune(ch)) {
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
