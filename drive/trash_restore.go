package drive

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"

	"hnd/clouddrive/journal"
)

// RestoreTrash is an explicit reversible operation in the generated
// fixture scope. Verify the original parent, content and title and use
// the current strong ETag. The caller retains the exact snapshot.
func (s *MutationScope) RestoreTrash(ctx context.Context, b NamespaceNode, data []byte) (File, error) {
	id := b.File.ID
	if !s.issued[id] || b.File.MimeType == FolderMime || b.File.Size == nil || *b.File.Size != int64(len(data)) || b.File.SHA256 != hashContent(string(data)) {
		return File{}, errors.New("restore requires enrolled snapshot")
	}
	if e := s.verifyParent(ctx, b.Parent); e != nil {
		return File{}, e
	}
	if _, e := s.client.checkNamespaceDestination(ctx, b.Parent, b.File.Name, id); e != nil {
		return File{}, e
	}
	response, e := s.client.request(ctx, "/files/"+id, url.Values{"fields": {namespaceFields}})
	if e != nil {
		return File{}, e
	}
	var current namespaceMeta
	e = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&current)
	response.Body.Close()
	if e != nil || current.ID != id || current.Name != b.File.Name || len(current.Parents) != 1 || current.Parents[0] != b.Parent || !sameContent(current.File, b.File) {
		return File{}, journal.ErrConflict
	}
	if !current.Trashed {
		return current.File, nil
	}
	q := url.Values{"fields": {namespaceV2Fields}, "updateViewedDate": {"false"}}
	endpoint := "https://www.googleapis.com/drive/v2/files/" + id + "?" + q.Encode()
	response, e = transferRequest(ctx, s.client.http, http.MethodGet, endpoint, nil, nil)
	if e != nil {
		return File{}, e
	}
	var v namespaceV2
	e = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&v)
	code := response.StatusCode
	response.Body.Close()
	if e != nil || code != 200 || v.ID != id || v.Title != b.File.Name || v.Version != current.Version || !v.Labels.Trashed || len(v.Parents) != 1 || v.Parents[0].ID != b.Parent || !strongTag(v.ETag) {
		return File{}, journal.ErrConflict
	}
	response, e = transferRequest(ctx, s.client.http, http.MethodPatch, endpoint, []byte(`{"labels":{"trashed":false}}`), map[string]string{"Content-Type": "application/json; charset=UTF-8", "If-Match": v.ETag})
	if e != nil {
		return File{}, e
	}
	code = response.StatusCode
	response.Body.Close()
	if code == 412 || code == 409 {
		return File{}, journal.ErrConflict
	}
	if code != 200 {
		return File{}, statusError("scoped trash restore", code)
	}
	final, e := s.node(ctx, id)
	if e != nil || !sameMutationBaseline(final, b) {
		return File{}, errors.Join(e, journal.ErrConflict)
	}
	return final.File, nil
}
