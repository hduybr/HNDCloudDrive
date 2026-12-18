package drive

import (
	"context"
	"io"
)

// SyncRemote combines official read APIs with the conditional writer. The
// default constructor intentionally leaves remote mutation disabled.
type SyncRemote struct {
	*Client
	writer *ConditionalWriter
}

func NewSyncRemote(client *Client) *SyncRemote {
	return &SyncRemote{Client: client, writer: NewConditionalWriter(client)}
}
func (r *SyncRemote) Update(ctx context.Context, id, base, digest string, size int64, body io.Reader) (File, error) {
	return r.writer.Update(ctx, id, base, digest, size, body)
}
