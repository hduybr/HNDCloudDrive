package drive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const resumableBase = "https://www.googleapis.com/upload/drive/v3"
const TransferChunk int64 = 4 << 20

// This capability is only for a generated new binary identity. Existing
// file updates continue to require the verified small conditional writer.
type ResumableCreation struct {
	Mutation NamespaceMutation
	Session  string // sensitive: caller persists in an account-bound protected store
}

func verifyTransferPayload(r io.ReaderAt, size int64, digest string) error {
	if size <= 0 || size > 5_000_000_000_000 {
		return errors.New("invalid transfer size")
	}
	h := sha256.New()
	n, e := io.Copy(h, io.NewSectionReader(r, 0, size))
	if e != nil || n != size || hex.EncodeToString(h.Sum(nil)) != digest {
		return errors.New("immutable transfer snapshot mismatch")
	}
	return nil
}
func (s *MutationScope) validCreation(m NamespaceMutation) bool {
	h, e := hex.DecodeString(m.SHA256)
	return m.Kind == "create" && !m.Directory && s.issued[m.ID] && m.ID != m.Parent && validID(m.Parent) && portableName(m.Name) && m.Size > 0 && m.Size <= 5_000_000_000_000 && e == nil && len(h) == 32
}
func (s *MutationScope) BeginCreation(ctx context.Context, m NamespaceMutation, r io.ReaderAt) (ResumableCreation, error) {
	if !s.validCreation(m) {
		return ResumableCreation{}, errors.New("outside generated transfer scope")
	}
	if e := verifyTransferPayload(r, m.Size, m.SHA256); e != nil {
		return ResumableCreation{}, e
	}
	if e := s.verifyParent(ctx, m.Parent); e != nil {
		return ResumableCreation{}, e
	}
	if _, e := s.client.checkNamespaceDestination(ctx, m.Parent, m.Name, m.ID); e != nil {
		return ResumableCreation{}, e
	}
	b, e := json.Marshal(map[string]any{"id": m.ID, "name": m.Name, "parents": []string{m.Parent}, "mimeType": "application/octet-stream"})
	if e != nil {
		return ResumableCreation{}, e
	}
	q := url.Values{"uploadType": {"resumable"}, "fields": {namespaceFields}}
	resp, e := transferRequest(ctx, s.client.http, http.MethodPost, resumableBase+"/files?"+q.Encode(), b, map[string]string{"Content-Type": "application/json; charset=UTF-8", "X-Upload-Content-Type": "application/octet-stream", "X-Upload-Content-Length": strconv.FormatInt(m.Size, 10)})
	if e != nil {
		return ResumableCreation{}, e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return ResumableCreation{}, statusError("start scoped resumable create", resp.StatusCode)
	}
	session := resp.Header.Get("Location")
	if !validSessionURL(session, resumableBase) {
		return ResumableCreation{}, errors.New("invalid scoped resumable endpoint")
	}
	return ResumableCreation{m, session}, nil
}

type CreationProgress struct {
	Offset int64
	Done   bool
	Node   NamespaceNode
}

func (s *MutationScope) transferResponse(ctx context.Context, r *http.Response, m NamespaceMutation) (CreationProgress, error) {
	defer r.Body.Close()
	if r.StatusCode == 308 {
		n, e := resumeOffset(r, m.Size)
		return CreationProgress{Offset: n}, e
	}
	if r.StatusCode != 200 && r.StatusCode != 201 {
		return CreationProgress{}, statusError("resumable create progress", r.StatusCode)
	}
	var meta namespaceMeta
	if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&meta) != nil {
		return CreationProgress{}, errors.New("resumable acknowledgement invalid")
	}
	n := NamespaceNode{File: meta.File, LocalName: meta.Name}
	if len(meta.Parents) == 1 {
		n.Parent = meta.Parents[0]
	}
	if !mutationMatches(n, m) {
		return CreationProgress{}, errors.New("resumable acknowledgement identity mismatch")
	}
	final, e := s.node(ctx, m.ID)
	if e != nil || !mutationMatches(final, m) {
		return CreationProgress{}, errors.Join(e, errors.New("resumable final state not confirmed"))
	}
	return CreationProgress{Offset: m.Size, Done: true, Node: final}, nil
}

// Each invocation asks the server where to continue. At most maxChunks
// are sent (0 means all). The snapshot must be immutable while open.
func (s *MutationScope) ContinueCreation(ctx context.Context, state ResumableCreation, src io.ReaderAt, maxChunks int) (CreationProgress, error) {
	m := state.Mutation
	if !s.validCreation(m) || !validSessionURL(state.Session, resumableBase) || maxChunks < 0 {
		return CreationProgress{}, errors.New("invalid protected transfer state")
	}
	if e := verifyTransferPayload(src, m.Size, m.SHA256); e != nil {
		return CreationProgress{}, e
	}
	if e := s.verifyParent(ctx, m.Parent); e != nil {
		return CreationProgress{}, e
	}
	// Completion may have occurred before the prior process saw its reply.
	if f, e := s.node(ctx, m.ID); e == nil {
		if !mutationMatches(f, m) {
			return CreationProgress{}, ErrRemoteChanged
		}
		return CreationProgress{Offset: m.Size, Done: true, Node: f}, nil
	}
	resp, e := transferRequest(ctx, s.client.http, http.MethodPut, state.Session, nil, map[string]string{"Content-Range": fmt.Sprintf("bytes */%d", m.Size)})
	if e != nil {
		return CreationProgress{}, e
	}
	result, e := s.transferResponse(ctx, resp, m)
	if e != nil || result.Done {
		return result, e
	}
	for count := 0; !result.Done && (maxChunks == 0 || count < maxChunks); count++ {
		if e = ctx.Err(); e != nil {
			return result, e
		}
		start := result.Offset
		end := start + TransferChunk
		if end > m.Size {
			end = m.Size
		}
		if start < 0 || start >= m.Size || end <= start {
			return result, errors.New("invalid transfer offset")
		}
		b := make([]byte, end-start)
		n, e := src.ReadAt(b, start)
		if e != nil || n != len(b) {
			return result, errors.New("immutable snapshot read failed")
		}
		resp, e = transferRequest(ctx, s.client.http, http.MethodPut, state.Session, b, map[string]string{"Content-Type": "application/octet-stream", "Content-Range": fmt.Sprintf("bytes %d-%d/%d", start, end-1, m.Size)})
		if e != nil {
			return result, e
		}
		next, e := s.transferResponse(ctx, resp, m)
		if e != nil {
			return result, e
		}
		if next.Offset <= start || next.Offset > end {
			return result, errors.New("unexpected acknowledged transfer offset")
		}
		result = next
	}
	return result, nil
}

// DownloadRange accepts only an exact 206 response for the requested
// binary version/byte range. The caller verifies the complete file digest
// before publishing. No partial data is ever a hydrated snapshot.
func (c *Client) DownloadRange(ctx context.Context, f File, start, end int64) (io.ReadCloser, error) {
	if _, e := key(f); e != nil {
		return nil, e
	}
	if start < 0 || end <= start || end > *f.Size {
		return nil, errors.New("invalid download range")
	}
	current, e := c.Metadata(ctx, f.ID)
	if e != nil {
		return nil, e
	}
	if current.Trashed || !sameContent(current, f) {
		return nil, ErrRemoteChanged
	}
	q := url.Values{"alt": {"media"}, "supportsAllDrives": {"true"}}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/files/"+f.ID+"?"+q.Encode(), nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end-1))
	req.Header.Set("Accept-Encoding", "identity")
	res, e := c.http.Do(req)
	if e != nil {
		return nil, errors.New("range connection failed")
	}
	if res.StatusCode != 206 || res.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", start, end-1, *f.Size) || res.ContentLength != end-start || strings.TrimSpace(res.Header.Get("Content-Encoding")) != "" {
		res.Body.Close()
		return nil, errors.New("range response not verified")
	}
	return res.Body, nil
}
