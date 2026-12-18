package drive

import (
	"net/http"
	"testing"
)

func TestResumeOffsetValidation(t *testing.T) {
	for _, v := range []struct {
		status      int
		rangeHeader string
		want        int64
		ok          bool
	}{
		{308, "", 0, true}, {308, "bytes=0-1048575", 1048576, true}, {308, "bytes=1-10", 0, false}, {308, "bytes=0-9999999", 0, false}, {200, "", 0, false}, {308, "bytes=0--1", 0, false},
	} {
		r := &http.Response{StatusCode: v.status, Header: make(http.Header)}
		if v.rangeHeader != "" {
			r.Header.Set("Range", v.rangeHeader)
		}
		n, e := resumeOffset(r, 6*1024*1024)
		if (e == nil) != v.ok || n != v.want {
			t.Fatalf("offset %q => %d %v", v.rangeHeader, n, e)
		}
	}
}
func TestResumableSessionURLBoundToOrigin(t *testing.T) {
	base := "https://www.googleapis.com/upload/drive/v3"
	for _, v := range []struct {
		url string
		ok  bool
	}{
		{base + "/files?upload_id=x", true}, {"https://evil.invalid/upload/drive/v3/files?upload_id=x", false}, {base + "/files?other=x", false}, {base + "/files/other?upload_id=x", false}, {"http://www.googleapis.com/upload/drive/v3/files?upload_id=x", false}, {base + "/files?upload_id=x#fragment", false},
	} {
		if validSessionURL(v.url, base) != v.ok {
			t.Fatalf("incorrect URL decision: %s", v.url)
		}
	}
}
