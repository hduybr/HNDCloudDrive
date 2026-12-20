package gdrive

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	"golang.org/x/oauth2"
	"hnd/clouddrive/workspace"
)

const WorkspaceIndexDocument = "workspace-index"

// DocumentFolder identifies an app-created child; load both bindings from the
// authenticated workspace registry, never from user-supplied folder IDs.
type DocumentFolder struct {
	Anchor   Binding
	Document Binding
}

func validDocumentFolder(b DocumentFolder) bool {
	return validBinding(b.Anchor) && validBinding(b.Document) &&
		b.Anchor.Scope.Document == WorkspaceIndexDocument && sha.MatchString(b.Document.Scope.Document) &&
		b.Anchor.Scope.Workspace == b.Document.Scope.Workspace && b.Anchor.PermissionID == b.Document.PermissionID &&
		b.Anchor.FolderID != b.Document.FolderID
}

func productFolderName(scope workspace.Scope) string { return "HND Document " + scope.Document }

func verifyProductAnchor(ctx context.Context, h *http.Client, b Binding) error {
	var m metadata
	if err := getJSON(ctx, h, api+"/files/"+b.FolderID, url.Values{"fields": {objectFields}}, &m); err != nil {
		return ErrEnrollment
	}
	if m.ID != b.FolderID || m.Trashed || m.MimeType != folderType || m.Name != rootName(b.Scope) ||
		!matchProps(m.AppProperties, props(b.Scope, "root", "", "", "")) {
		return ErrEnrollment
	}
	return nil
}

// PrepareDocumentFolder reserves a fresh child id without creating a folder.
// Persist the exact returned binding before ActivateDocumentFolder.
func PrepareDocumentFolder(ctx context.Context, src oauth2.TokenSource, anchor Binding, key string) (DocumentFolder, error) {
	return prepareDocumentFolder(ctx, src, anchor, key, http.DefaultTransport)
}

func prepareDocumentFolder(ctx context.Context, src oauth2.TokenSource, anchor Binding, key string, rt http.RoundTripper) (DocumentFolder, error) {
	b := DocumentFolder{Anchor: anchor, Document: Binding{Scope: workspace.Scope{Workspace: anchor.Scope.Workspace, Document: key}, PermissionID: anchor.PermissionID, FolderID: "pending"}}
	if src == nil || rt == nil || !validDocumentFolder(b) {
		return DocumentFolder{}, ErrEnrollment
	}
	a := &Adapter{src: src, rt: rt, binding: anchor}
	h, err := a.lease(ctx)
	if err != nil {
		return DocumentFolder{}, err
	}
	if err = verifyProductAnchor(ctx, h, anchor); err != nil {
		return DocumentFolder{}, err
	}
	if b.Document.FolderID, err = generate(ctx, h); err != nil {
		return DocumentFolder{}, err
	}
	if !validDocumentFolder(b) {
		return DocumentFolder{}, ErrEnrollment
	}
	return b, nil
}

// OpenDocumentFolder never creates a folder or trusts an arbitrary Drive ID.
func OpenDocumentFolder(ctx context.Context, src oauth2.TokenSource, b DocumentFolder) (*Adapter, error) {
	return openDocumentFolder(ctx, src, b, http.DefaultTransport, false)
}

// ActivateDocumentFolder creates the exact previously allocated child under
// the verified anchor. A conflict is only accepted after exact re-verification.
func ActivateDocumentFolder(ctx context.Context, src oauth2.TokenSource, b DocumentFolder) (*Adapter, error) {
	return openDocumentFolder(ctx, src, b, http.DefaultTransport, true)
}

func openDocumentFolder(ctx context.Context, src oauth2.TokenSource, b DocumentFolder, rt http.RoundTripper, allowCreate bool) (*Adapter, error) {
	if src == nil || rt == nil || !validDocumentFolder(b) {
		return nil, ErrEnrollment
	}
	a := &Adapter{src: src, rt: rt, binding: b.Document, anchor: &b.Anchor, known: map[string]workspace.Revision{}}
	h, err := a.verified(ctx)
	if err == nil {
		return a, nil
	}
	if err != httpStatus(http.StatusNotFound) || !allowCreate {
		return nil, err
	}
	// Verify parent/account a second time immediately before the create. The
	// child GET is the only operation permitted to produce create eligibility.
	h, err = a.lease(ctx)
	if err != nil {
		return nil, err
	}
	if err = verifyProductAnchor(ctx, h, b.Anchor); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]any{"id": b.Document.FolderID, "name": productFolderName(b.Document.Scope), "mimeType": folderType, "parents": []string{b.Anchor.FolderID}, "appProperties": props(b.Document.Scope, "document", "", "", "")})
	if err != nil {
		return nil, err
	}
	raw, err := request(ctx, h, http.MethodPost, api+"/files", url.Values{"fields": {"id"}}, "application/json; charset=UTF-8", payload, maxJSON)
	if err != nil && err != httpStatus(http.StatusConflict) {
		return nil, err
	}
	if err == nil {
		var got struct{ ID string }
		if json.Unmarshal(raw, &got) != nil || got.ID != b.Document.FolderID {
			return nil, ErrEnrollment
		}
	}
	if _, err = a.verified(ctx); err != nil {
		return nil, err
	}
	return a, nil
}
