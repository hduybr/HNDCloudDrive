package drive

import (
	"context"
	"errors"
	"io"
	"net/http"
)

// MultiFixture is a write-capable test scope constructed exclusively from a
// new synthetic folder and its freshly created children. No caller-provided
// existing ID can enter the scope.
type MultiFixture struct {
	client *Client
	files  map[string]*IsolatedRemote
}

func CreateMultiFixture(ctx context.Context, c *Client) (scope *MultiFixture, folder File, plan TreePlan, err error) {
	hc := *c.http
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c = &Client{http: &hc, base: c.base}
	folder, want, err := c.CreatePreviewTreeFixture(ctx)
	if err != nil {
		return
	}
	plan, err = PlanPreviewTree(ctx, c, folder.ID)
	if err != nil {
		return
	}
	if plan.Unsupported != 0 || len(want) != 4 || len(plan.Entries) != 5 {
		return nil, folder, plan, errors.New("unexpected multi-file fixture")
	}
	m := &MultiFixture{client: c, files: make(map[string]*IsolatedRemote)}
	for _, entry := range plan.Entries {
		if entry.Directory {
			continue
		}
		f := entry.File
		expected, ok := want[f.ID]
		if !ok || expected != f.SHA256 || f.Size == nil {
			return nil, folder, plan, errors.New("outside generated fixture")
		}
		m.files[f.ID] = &IsolatedRemote{Client: c, id: f.ID, name: f.Name, v2: "https://www.googleapis.com/drive/v2", upload2: "https://www.googleapis.com/upload/drive/v2"}
	}
	if len(m.files) != 4 {
		return nil, folder, plan, errors.New("incomplete fixture scope")
	}
	return m, folder, plan, nil
}
func (m *MultiFixture) Metadata(ctx context.Context, id string) (File, error) {
	f, ok := m.files[id]
	if !ok {
		return File{}, errors.New("outside multi fixture")
	}
	return f.Metadata(ctx, id)
}
func (m *MultiFixture) Download(ctx context.Context, file File) (io.ReadCloser, error) {
	f, ok := m.files[file.ID]
	if !ok {
		return nil, errors.New("outside multi fixture")
	}
	return f.Download(ctx, file)
}
func (m *MultiFixture) Changes(ctx context.Context, cursor string) (ChangePage, error) {
	p, e := m.client.Changes(ctx, cursor)
	if e != nil {
		return p, e
	}
	result := p.Changes[:0]
	for _, v := range p.Changes {
		if _, ok := m.files[v.FileID]; ok {
			result = append(result, v)
		}
	}
	p.Changes = result
	return p, nil
}
func (m *MultiFixture) Update(ctx context.Context, id, base, digest string, size int64, body io.Reader) (File, error) {
	f, ok := m.files[id]
	if !ok {
		return File{}, errors.New("outside multi fixture")
	}
	return f.Update(ctx, id, base, digest, size, body)
}
func (m *MultiFixture) WriteFixture(ctx context.Context, id, expected, content string) (File, error) {
	f, ok := m.files[id]
	if !ok {
		return File{}, errors.New("outside multi fixture")
	}
	return f.WriteFixture(ctx, expected, content)
}
