package drive

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
)

// CreatePreviewTreeFixture creates only a fresh folder and its own children.
// It never accepts an existing folder ID and never updates or deletes any
// existing cloud object. Test artifacts remain available for inspection.
func (c *Client) CreatePreviewTreeFixture(ctx context.Context) (root File, want map[string]string, err error) {
	hc := *c.http
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var nonce [12]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return
	}
	createFolder := func(name, parent string) (File, error) {
		meta := map[string]any{"name": name, "mimeType": FolderMime}
		if parent != "" {
			meta["parents"] = []string{parent}
		}
		b, e := json.Marshal(meta)
		if e != nil {
			return File{}, e
		}
		q := url.Values{"fields": {fields}}
		r, e := transferRequest(ctx, &hc, http.MethodPost, c.base+"/files?"+q.Encode(), b, map[string]string{"Content-Type": "application/json; charset=UTF-8"})
		if e != nil {
			return File{}, e
		}
		defer r.Body.Close()
		var f File
		if (r.StatusCode != 200 && r.StatusCode != 201) || json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&f) != nil || !validID(f.ID) || f.Name != name || f.MimeType != FolderMime || f.Trashed {
			return File{}, errors.New("new fixture folder not confirmed")
		}
		return f, nil
	}
	root, err = createFolder("HNDCloudDrive-tree-"+hex.EncodeToString(nonce[:]), "")
	if err != nil {
		return
	}
	sub, err := createFolder("Tài liệu", root.ID)
	if err != nil {
		return
	}
	if sub.ID == root.ID {
		return root, nil, errors.New("invalid fixture folder identity")
	}
	want = map[string]string{}
	createFile := func(parent, name, body string) error {
		if parent != root.ID && parent != sub.ID {
			return errors.New("outside fixture folder")
		}
		var b bytes.Buffer
		m := multipart.NewWriter(&b)
		part, e := m.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/json; charset=UTF-8"}})
		if e != nil {
			return e
		}
		if e = json.NewEncoder(part).Encode(map[string]any{"name": name, "parents": []string{parent}, "mimeType": "application/octet-stream"}); e != nil {
			return e
		}
		part, e = m.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/octet-stream"}})
		if e != nil {
			return e
		}
		if _, e = io.WriteString(part, body); e != nil {
			return e
		}
		if e = m.Close(); e != nil {
			return e
		}
		q := url.Values{"uploadType": {"multipart"}, "fields": {fields}}
		r, e := transferRequest(ctx, &hc, http.MethodPost, "https://www.googleapis.com/upload/drive/v3/files?"+q.Encode(), b.Bytes(), map[string]string{"Content-Type": "multipart/related; boundary=" + m.Boundary()})
		if e != nil {
			return e
		}
		defer r.Body.Close()
		var f File
		if (r.StatusCode != 200 && r.StatusCode != 201) || json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&f) != nil || !validID(f.ID) || f.Name != name || !exactContent(f, f.ID, body) {
			return errors.New("fixture file upload not confirmed")
		}
		if f.ID == root.ID || f.ID == sub.ID {
			return errors.New("invalid fixture file identity")
		}
		if _, exists := want[f.ID]; exists {
			return errors.New("repeated fixture identity")
		}
		want[f.ID] = hashContent(body)
		return nil
	}
	for _, v := range []struct{ parent, name, body string }{
		{root.ID, "Report.txt", "HND case collision A\n"},
		{root.ID, "report.txt", "HND case collision B\n"},
		{root.ID, "CON.txt", "HND Windows reserved name\n"},
		{sub.ID, "Báo cáo.txt", string(bytes.Repeat([]byte("HND unicode nested test data\n"), 32768))},
	} {
		if err = createFile(v.parent, v.name, v.body); err != nil {
			return
		}
	}
	return
}
