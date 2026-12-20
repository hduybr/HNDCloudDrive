package gdrive

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"

	"golang.org/x/oauth2"
	"hnd/clouddrive/workspace"
)

const (
	indexedDocumentKind = "indexed-document-v1"
	indexedNameKey      = "hndLocalName"
	maxIndexedDocuments = 64
	maxIndexPages       = 12
)

var ErrProductIndex = errors.New("product document index is malformed, ambiguous or out of scope")

// IndexedDocument is an authenticated folder binding plus exact safe basename.
// It is not permission to overwrite a local file or adopt an arbitrary Drive
// folder; callers must durably seal the index/checkpoint before adoption.
type IndexedDocument struct {
	Name   string
	Folder DocumentFolder
}

func indexedProps(scope workspace.Scope, name string) map[string]string {
	m := props(scope, indexedDocumentKind, "", "", "")
	m[indexedNameKey] = name
	return m
}

func validIndexedDocument(d IndexedDocument) bool {
	if !validDocumentFolder(d.Folder) || d.Folder.Document.FolderID == "pending" || workspace.ProductTransientName(d.Name) {
		return false
	}
	key, e := workspace.ProductDocumentKey(d.Name)
	return e == nil && d.Folder.Document.Scope.Document == key
}

func validProductChildMetadata(m metadata, anchor, child Binding, properties map[string]string) bool {
	return validDocumentFolder(DocumentFolder{Anchor: anchor, Document: child}) && m.ID == child.FolderID && !m.Trashed &&
		m.MimeType == folderType && m.Name == productFolderName(child.Scope) &&
		len(m.Parents) == 1 && m.Parents[0] == anchor.FolderID && matchProps(m.AppProperties, properties)
}

type indexInventory struct {
	indexed  map[string]IndexedDocument
	occupied map[string]bool // Includes checked legacy enrollments; never adopt them.
}

// ListIndexedDocuments reads one complete, exact app-owned folder index and
// refuses missing/mutated previous records. previous belongs to the caller's
// authenticated durable checkpoint, not arbitrary user-supplied metadata.
func ListIndexedDocuments(ctx context.Context, src oauth2.TokenSource, anchor Binding, previous []IndexedDocument) ([]IndexedDocument, error) {
	return listIndexedDocuments(ctx, src, anchor, previous, http.DefaultTransport)
}

// CheckpointIndexedDocuments returns no usable result if persisting the
// complete observed identity set fails. save must be transactional and retain
// the binding's previous exact records between restarts.
func CheckpointIndexedDocuments(ctx context.Context, src oauth2.TokenSource, anchor Binding, previous []IndexedDocument, save func([]IndexedDocument) error) ([]IndexedDocument, error) {
	if save == nil {
		return nil, ErrProductIndex
	}
	got, e := ListIndexedDocuments(ctx, src, anchor, previous)
	if e != nil {
		return nil, e
	}
	if e = save(append([]IndexedDocument(nil), got...)); e != nil {
		return nil, e
	}
	return got, nil
}

func listIndexedDocuments(ctx context.Context, src oauth2.TokenSource, anchor Binding, previous []IndexedDocument, rt http.RoundTripper) ([]IndexedDocument, error) {
	if len(previous) > maxIndexedDocuments {
		return nil, ErrProductIndex
	}
	checked, e := indexClient(ctx, src, anchor, rt)
	if e != nil {
		return nil, e
	}
	listing, e := readProductIndex(ctx, checked, anchor)
	if e != nil {
		return nil, e
	}
	seen := map[string]bool{}
	for _, d := range previous {
		k := d.Folder.Document.Scope.Document
		if !validIndexedDocument(d) || d.Folder.Anchor != anchor || seen[k] {
			return nil, ErrProductIndex
		}
		seen[k] = true
		now, ok := listing.indexed[k]
		if !ok {
			return nil, workspace.ErrIncomplete
		}
		if now != d {
			return nil, ErrProductIndex
		}
	}
	out := make([]IndexedDocument, 0, len(listing.indexed))
	for _, d := range listing.indexed {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Folder.Document.Scope.Document < out[j].Folder.Document.Scope.Document
	})
	return out, nil
}

func indexClient(ctx context.Context, src oauth2.TokenSource, anchor Binding, rt http.RoundTripper) (*http.Client, error) {
	if src == nil || rt == nil || !validBinding(anchor) || anchor.Scope.Document != WorkspaceIndexDocument {
		return nil, ErrEnrollment
	}
	a := &Adapter{src: src, rt: rt, binding: anchor}
	h, e := a.lease(ctx)
	if e != nil {
		return nil, e
	}
	if e = verifyProductAnchor(ctx, h, anchor); e != nil {
		return nil, e
	}
	return h, nil
}

func readProductIndex(ctx context.Context, h *http.Client, anchor Binding) (indexInventory, error) {
	out := indexInventory{indexed: map[string]IndexedDocument{}, occupied: map[string]bool{}}
	seenID, seenCursor := map[string]bool{}, map[string]bool{}
	next := ""
	for page := 0; page < maxIndexPages; page++ {
		q := url.Values{
			"q":      {"'" + anchor.FolderID + "' in parents and trashed = false and (appProperties has { key='hndKind' and value='" + indexedDocumentKind + "' } or appProperties has { key='hndKind' and value='document' })"},
			"spaces": {"drive"}, "corpora": {"user"}, "pageSize": {"64"},
			"fields": {"nextPageToken,incompleteSearch,files(" + objectFields + ")"},
		}
		if next != "" {
			q.Set("pageToken", next)
		}
		var got struct {
			Files            []metadata
			NextPageToken    string
			IncompleteSearch bool
		}
		if e := getJSON(ctx, h, api+"/files", q, &got); e != nil {
			return indexInventory{}, e
		}
		if got.IncompleteSearch || len(got.Files)+len(seenID) > maxIndexedDocuments {
			return indexInventory{}, workspace.ErrIncomplete
		}
		for _, m := range got.Files {
			key := m.AppProperties["hndDocument"]
			child := Binding{Scope: workspace.Scope{Workspace: anchor.Scope.Workspace, Document: key}, PermissionID: anchor.PermissionID, FolderID: m.ID}
			if seenID[m.ID] || out.occupied[key] {
				return indexInventory{}, ErrProductIndex
			}
			switch m.AppProperties["hndKind"] {
			case "document":
				if !validProductChildMetadata(m, anchor, child, props(child.Scope, "document", "", "", "")) {
					return indexInventory{}, ErrProductIndex
				}
			case indexedDocumentKind:
				d := IndexedDocument{Name: m.AppProperties[indexedNameKey], Folder: DocumentFolder{Anchor: anchor, Document: child}}
				if !validIndexedDocument(d) || !validProductChildMetadata(m, anchor, child, indexedProps(child.Scope, d.Name)) {
					return indexInventory{}, ErrProductIndex
				}
				out.indexed[key] = d
			default:
				return indexInventory{}, ErrProductIndex
			}
			seenID[m.ID] = true
			out.occupied[key] = true
		}
		next = got.NextPageToken
		if next == "" {
			return out, nil
		}
		if len(next) > 8192 || seenCursor[next] {
			return indexInventory{}, workspace.ErrIncomplete
		}
		seenCursor[next] = true
	}
	return indexInventory{}, workspace.ErrIncomplete
}

// PrepareIndexedDocument allocates an unused ID. A distinct, authorized
// workspace enrollment owner must seal this exact result before activation.
// Drive does not provide unique filenames under a folder; do not grant two
// installations concurrent enrollment ownership.
func PrepareIndexedDocument(ctx context.Context, src oauth2.TokenSource, anchor Binding, name string) (IndexedDocument, error) {
	return prepareIndexedDocument(ctx, src, anchor, name, http.DefaultTransport)
}

func prepareIndexedDocument(ctx context.Context, src oauth2.TokenSource, anchor Binding, name string, rt http.RoundTripper) (IndexedDocument, error) {
	key, e := workspace.ProductDocumentKey(name)
	if e != nil || workspace.ProductTransientName(name) {
		return IndexedDocument{}, ErrProductIndex
	}
	h, e := indexClient(ctx, src, anchor, rt)
	if e != nil {
		return IndexedDocument{}, e
	}
	observed, e := readProductIndex(ctx, h, anchor)
	if e != nil {
		return IndexedDocument{}, e
	}
	if observed.occupied[key] || len(observed.occupied) >= maxIndexedDocuments {
		return IndexedDocument{}, ErrProductIndex
	}
	id, e := generate(ctx, h)
	if e != nil {
		return IndexedDocument{}, e
	}
	d := IndexedDocument{Name: name, Folder: DocumentFolder{Anchor: anchor, Document: Binding{Scope: workspace.Scope{Workspace: anchor.Scope.Workspace, Document: key}, PermissionID: anchor.PermissionID, FolderID: id}}}
	if !validIndexedDocument(d) {
		return IndexedDocument{}, ErrProductIndex
	}
	return d, nil
}

// OpenIndexedDocument never creates anything and re-proves the exact name,
// account, id, folder marker and placement for every subsequent adapter call.
func OpenIndexedDocument(ctx context.Context, src oauth2.TokenSource, d IndexedDocument) (*Adapter, error) {
	return openIndexedDocument(ctx, src, d, http.DefaultTransport, false)
}

// ActivateIndexedDocument creates only its exact pre-reserved sealed id. It
// never follows a same-name file, and never repairs conflicting index records.
func ActivateIndexedDocument(ctx context.Context, src oauth2.TokenSource, d IndexedDocument) (*Adapter, error) {
	return openIndexedDocument(ctx, src, d, http.DefaultTransport, true)
}

func openIndexedDocument(ctx context.Context, src oauth2.TokenSource, d IndexedDocument, rt http.RoundTripper, create bool) (*Adapter, error) {
	if src == nil || rt == nil || !validIndexedDocument(d) {
		return nil, ErrProductIndex
	}
	anchor, child := d.Folder.Anchor, d.Folder.Document
	a := &Adapter{src: src, rt: rt, binding: child, anchor: &anchor, indexedName: d.Name, known: map[string]workspace.Revision{}}
	if h, e := a.verified(ctx); e == nil {
		// A direct GET alone cannot catch another child claiming this key.
		// Re-prove it in the complete current listing before returning.
		if e = verifyIndexedListed(ctx, h, d); e != nil {
			return nil, e
		}
		return a, nil
	} else if !errors.Is(e, httpStatus(http.StatusNotFound)) || !create {
		return nil, e
	}
	h, e := indexClient(ctx, src, anchor, rt)
	if e != nil {
		return nil, e
	}
	observed, e := readProductIndex(ctx, h, anchor)
	if e != nil {
		return nil, e
	}
	if observed.occupied[child.Scope.Document] || len(observed.occupied) >= maxIndexedDocuments {
		return nil, ErrProductIndex
	}
	payload, e := json.Marshal(map[string]any{
		"id": child.FolderID, "name": productFolderName(child.Scope), "mimeType": folderType,
		"parents": []string{anchor.FolderID}, "appProperties": indexedProps(child.Scope, d.Name),
	})
	if e != nil {
		return nil, e
	}
	raw, e := request(ctx, h, http.MethodPost, api+"/files", url.Values{"fields": {"id"}}, "application/json; charset=UTF-8", payload, maxJSON)
	if e != nil && !errors.Is(e, httpStatus(http.StatusConflict)) {
		return nil, e
	}
	if e == nil {
		var got struct{ ID string }
		if json.Unmarshal(raw, &got) != nil || got.ID != child.FolderID {
			return nil, ErrProductIndex
		}
	}
	h, e = a.verified(ctx)
	if e != nil {
		return nil, e
	}
	if e = verifyIndexedListed(ctx, h, d); e != nil {
		return nil, e
	}
	return a, nil
}

func verifyIndexedListed(ctx context.Context, h *http.Client, d IndexedDocument) error {
	got, e := readProductIndex(ctx, h, d.Folder.Anchor)
	if e != nil {
		return e
	}
	indexed, ok := got.indexed[d.Folder.Document.Scope.Document]
	if !ok {
		return workspace.ErrIncomplete
	}
	if indexed != d {
		return ErrProductIndex
	}
	return nil
}
