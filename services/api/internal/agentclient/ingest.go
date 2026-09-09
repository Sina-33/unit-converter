package agentclient

import (
	"context"

	"github.com/google/uuid"
)

// IngestRequest asks the agent runtime to parse, chunk, embed and index one
// document version.
//
// The bytes are not sent inline. The control plane owns object storage and
// mints a short-lived presigned URL for exactly this object; the runtime
// fetches it and verifies the content hash before indexing. That keeps storage
// credentials in one service, keeps a 50 MB PDF out of the JSON body, and
// makes the grant expire on its own.
type IngestRequest struct {
	ContractVersion   int       `json:"contract_version"`
	DocumentVersionID uuid.UUID `json:"document_version_id"`
	OrganizationID    uuid.UUID `json:"organization_id"`
	WorkspaceID       uuid.UUID `json:"workspace_id"`
	Filename          string    `json:"filename"`
	MimeType          string    `json:"mime_type"`
	SizeBytes         int64     `json:"size_bytes"`
	// ContentHash is hex-encoded SHA-256 of the object. The runtime refuses to
	// index bytes that do not match it.
	ContentHash string `json:"content_hash"`
	SourceURL   string `json:"source_url"`
}

func (c *Client) Ingest(ctx context.Context, req IngestRequest) (*Ack, error) {
	req.ContractVersion = ContractVersion
	return c.post(ctx, "/internal/v1/documents/ingest", req)
}
