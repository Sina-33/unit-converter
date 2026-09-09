package repo

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
)

type DocumentRepo struct{ db pg.Pool }

func NewDocumentRepo(db pg.Pool) *DocumentRepo          { return &DocumentRepo{db: db} }
func (r *DocumentRepo) WithTx(tx pg.Pool) *DocumentRepo { return &DocumentRepo{db: tx} }

// versionColumns is shared by every read so a new column is added in one place
// and cannot silently be missing from one of the scanners.
const versionColumns = `v.id, v.document_id, v.organization_id, v.workspace_id, v.version,
	v.content_hash, v.size_bytes, v.storage_key, v.status, COALESCE(v.status_detail, ''),
	v.page_count, COALESCE(v.parser, ''), v.ocr_applied, v.indexed_at, v.created_at, v.updated_at`

// CreateDocument inserts the logical document. Versions are added separately:
// re-uploading the same file adds a version to this row rather than creating a
// second document.
func (r *DocumentRepo) CreateDocument(ctx context.Context, d *domain.Document) error {
	err := r.db.QueryRow(ctx, `
		INSERT INTO documents
			(organization_id, workspace_id, filename, mime_type, source_type, created_by)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, created_at, updated_at`,
		d.OrganizationID, d.WorkspaceID, d.Filename, d.MimeType,
		nonEmpty(d.SourceType, "upload"), d.CreatedBy,
	).Scan(&d.ID, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return fmt.Errorf("repo: create document: %w", err)
	}
	return nil
}

// ByFilename finds a live document by its name within a workspace, which is how
// a re-upload is matched to the document it supersedes.
func (r *DocumentRepo) ByFilename(ctx context.Context, workspaceID uuid.UUID, filename string) (*domain.Document, error) {
	var d domain.Document
	err := r.db.QueryRow(ctx, `
		SELECT id, organization_id, workspace_id, filename, mime_type, source_type,
		       created_by, created_at, updated_at
		FROM documents
		WHERE workspace_id = $1 AND filename = $2 AND deleted_at IS NULL`,
		workspaceID, filename,
	).Scan(&d.ID, &d.OrganizationID, &d.WorkspaceID, &d.Filename, &d.MimeType,
		&d.SourceType, &d.CreatedBy, &d.CreatedAt, &d.UpdatedAt)
	if pg.IsNoRows(err) {
		return nil, domain.NotFound("document_not_found", "That document does not exist.")
	}
	if err != nil {
		return nil, fmt.Errorf("repo: document by filename: %w", err)
	}
	return &d, nil
}

// ByHash finds an existing version with identical content in this workspace.
// Deduplication is workspace-scoped on purpose: a global hash index would let
// one tenant learn whether another holds a given file.
func (r *DocumentRepo) ByHash(ctx context.Context, workspaceID uuid.UUID, hash []byte) (*domain.DocumentVersion, error) {
	var v domain.DocumentVersion
	err := r.db.QueryRow(ctx,
		`SELECT `+versionColumns+` FROM document_versions v
		 WHERE v.workspace_id = $1 AND v.content_hash = $2`,
		workspaceID, hash,
	).Scan(versionScanTargets(&v)...)
	if pg.IsNoRows(err) {
		return nil, domain.NotFound("version_not_found", "No such document version.")
	}
	if err != nil {
		return nil, fmt.Errorf("repo: version by hash: %w", err)
	}
	return &v, nil
}

// CreateVersion appends a version. The version number is computed inside the
// statement so two concurrent uploads cannot both claim the same number: the
// (document_id, version) unique constraint turns the loser into a retryable
// conflict rather than a corrupted history.
func (r *DocumentRepo) CreateVersion(ctx context.Context, v *domain.DocumentVersion) error {
	err := r.db.QueryRow(ctx, `
		INSERT INTO document_versions
			(document_id, organization_id, workspace_id, version, content_hash,
			 size_bytes, storage_key, status)
		SELECT $1, $2, $3,
		       COALESCE((SELECT MAX(version) FROM document_versions WHERE document_id = $1), 0) + 1,
		       $4, $5, $6, 'pending'
		RETURNING id, version, status, created_at, updated_at`,
		v.DocumentID, v.OrganizationID, v.WorkspaceID,
		v.ContentHash, v.SizeBytes, v.StorageKey,
	).Scan(&v.ID, &v.Version, &v.Status, &v.CreatedAt, &v.UpdatedAt)
	if pg.IsUniqueViolation(err, "uq_docver_hash_workspace") {
		return domain.Conflict("duplicate_document",
			"This exact file is already in the knowledge base.").Wrap(err)
	}
	if pg.IsUniqueViolation(err, "") {
		return domain.Conflict("version_conflict",
			"Another upload of this document is in progress. Try again.").Wrap(err)
	}
	if err != nil {
		return fmt.Errorf("repo: create document version: %w", err)
	}
	return nil
}

// UpdateStorageKey is used after CreateVersion assigns the version number,
// because the storage key embeds it.
func (r *DocumentRepo) UpdateStorageKey(ctx context.Context, versionID uuid.UUID, key string) error {
	_, err := r.db.Exec(ctx,
		`UPDATE document_versions SET storage_key = $2, updated_at = now() WHERE id = $1`,
		versionID, key)
	if err != nil {
		return fmt.Errorf("repo: update storage key: %w", err)
	}
	return nil
}

func (r *DocumentRepo) SetStatus(ctx context.Context, versionID uuid.UUID, status domain.DocumentStatus, detail string) error {
	_, err := r.db.Exec(ctx, `
		UPDATE document_versions
		SET status = $2, status_detail = NULLIF($3, ''), updated_at = now()
		WHERE id = $1`, versionID, string(status), detail)
	if err != nil {
		return fmt.Errorf("repo: set document status: %w", err)
	}
	return nil
}

// List returns documents with their newest version and chunk count. The
// LATERAL keeps it to one query instead of one per document, and the chunk
// count comes from the index itself rather than a denormalised counter that
// could drift from reality.
//
// The join is inner because a document and its first version are written in
// one transaction: a document with no version cannot exist, and pretending it
// might would mean nullable scanning on fifteen columns for a case the schema
// rules out.
func (r *DocumentRepo) List(ctx context.Context, workspaceID uuid.UUID, limit, offset int) ([]domain.Document, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := r.db.Query(ctx, `
		SELECT d.id, d.organization_id, d.workspace_id, d.filename, d.mime_type,
		       d.source_type, d.created_by, d.created_at, d.updated_at,
		       `+versionColumns+`,
		       (SELECT count(*) FROM document_chunks c WHERE c.document_version_id = v.id)
		FROM documents d
		JOIN LATERAL (
			SELECT * FROM document_versions dv
			WHERE dv.document_id = d.id
			ORDER BY dv.version DESC
			LIMIT 1
		) v ON TRUE
		WHERE d.workspace_id = $1 AND d.deleted_at IS NULL
		ORDER BY d.created_at DESC
		LIMIT $2 OFFSET $3`, workspaceID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("repo: list documents: %w", err)
	}
	defer rows.Close()

	out := make([]domain.Document, 0, limit)
	for rows.Next() {
		var d domain.Document
		var v domain.DocumentVersion
		targets := []any{
			&d.ID, &d.OrganizationID, &d.WorkspaceID, &d.Filename, &d.MimeType,
			&d.SourceType, &d.CreatedBy, &d.CreatedAt, &d.UpdatedAt,
		}
		targets = append(targets, versionScanTargets(&v)...)
		targets = append(targets, &v.ChunkCount)
		if err := rows.Scan(targets...); err != nil {
			return nil, 0, fmt.Errorf("repo: scan document: %w", err)
		}
		copied := v
		d.LatestVersion = &copied
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	var total int
	if err := r.db.QueryRow(ctx,
		`SELECT count(*) FROM documents WHERE workspace_id = $1 AND deleted_at IS NULL`,
		workspaceID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("repo: count documents: %w", err)
	}
	return out, total, nil
}

// ByID is workspace-scoped: an id from another tenant is not found, not
// forbidden, so existence itself does not leak.
func (r *DocumentRepo) ByID(ctx context.Context, workspaceID, documentID uuid.UUID) (*domain.Document, error) {
	var d domain.Document
	err := r.db.QueryRow(ctx, `
		SELECT id, organization_id, workspace_id, filename, mime_type, source_type,
		       created_by, created_at, updated_at
		FROM documents
		WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL`,
		documentID, workspaceID,
	).Scan(&d.ID, &d.OrganizationID, &d.WorkspaceID, &d.Filename, &d.MimeType,
		&d.SourceType, &d.CreatedBy, &d.CreatedAt, &d.UpdatedAt)
	if pg.IsNoRows(err) {
		return nil, domain.NotFound("document_not_found", "That document does not exist.")
	}
	if err != nil {
		return nil, fmt.Errorf("repo: document by id: %w", err)
	}
	return &d, nil
}

func (r *DocumentRepo) Versions(ctx context.Context, documentID uuid.UUID) ([]domain.DocumentVersion, error) {
	rows, err := r.db.Query(ctx,
		`SELECT `+versionColumns+`,
		        (SELECT count(*) FROM document_chunks c WHERE c.document_version_id = v.id)
		 FROM document_versions v WHERE v.document_id = $1 ORDER BY v.version DESC`,
		documentID)
	if err != nil {
		return nil, fmt.Errorf("repo: list versions: %w", err)
	}
	defer rows.Close()

	var out []domain.DocumentVersion
	for rows.Next() {
		var v domain.DocumentVersion
		targets := append(versionScanTargets(&v), &v.ChunkCount)
		if err := rows.Scan(targets...); err != nil {
			return nil, fmt.Errorf("repo: scan version: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *DocumentRepo) VersionByID(ctx context.Context, workspaceID, versionID uuid.UUID) (*domain.DocumentVersion, error) {
	var v domain.DocumentVersion
	err := r.db.QueryRow(ctx,
		`SELECT `+versionColumns+` FROM document_versions v
		 WHERE v.id = $1 AND v.workspace_id = $2`,
		versionID, workspaceID,
	).Scan(versionScanTargets(&v)...)
	if pg.IsNoRows(err) {
		return nil, domain.NotFound("version_not_found", "That document version does not exist.")
	}
	if err != nil {
		return nil, fmt.Errorf("repo: version by id: %w", err)
	}
	return &v, nil
}

func (r *DocumentRepo) LatestVersion(ctx context.Context, workspaceID, documentID uuid.UUID) (*domain.DocumentVersion, error) {
	var v domain.DocumentVersion
	err := r.db.QueryRow(ctx,
		`SELECT `+versionColumns+` FROM document_versions v
		 WHERE v.document_id = $1 AND v.workspace_id = $2
		 ORDER BY v.version DESC LIMIT 1`,
		documentID, workspaceID,
	).Scan(versionScanTargets(&v)...)
	if pg.IsNoRows(err) {
		return nil, domain.NotFound("version_not_found", "That document has no versions.")
	}
	if err != nil {
		return nil, fmt.Errorf("repo: latest version: %w", err)
	}
	return &v, nil
}

// SoftDelete hides a document from retrieval and from listings while leaving
// its chunks in place, so evidence already cited by a finished mission still
// resolves. Retrieval joins on `deleted_at IS NULL`, so a deleted document
// stops being searchable immediately.
func (r *DocumentRepo) SoftDelete(ctx context.Context, workspaceID, documentID uuid.UUID) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE documents SET deleted_at = now(), updated_at = now()
		WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL`,
		documentID, workspaceID)
	if err != nil {
		return fmt.Errorf("repo: delete document: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("document_not_found", "That document does not exist.")
	}
	return nil
}

// Stats backs the knowledge-base summary panel.
func (r *DocumentRepo) Stats(ctx context.Context, workspaceID uuid.UUID) (map[string]int64, error) {
	var docs, indexed, failed, processing, chunks, bytes int64
	err := r.db.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM documents WHERE workspace_id = $1 AND deleted_at IS NULL),
			(SELECT count(*) FROM document_versions WHERE workspace_id = $1 AND status = 'indexed'),
			(SELECT count(*) FROM document_versions WHERE workspace_id = $1 AND status = 'failed'),
			(SELECT count(*) FROM document_versions WHERE workspace_id = $1
			   AND status IN ('pending','parsing','chunking','embedding')),
			(SELECT count(*) FROM document_chunks WHERE workspace_id = $1),
			(SELECT COALESCE(sum(size_bytes), 0) FROM document_versions WHERE workspace_id = $1)`,
		workspaceID).Scan(&docs, &indexed, &failed, &processing, &chunks, &bytes)
	if err != nil {
		return nil, fmt.Errorf("repo: document stats: %w", err)
	}
	return map[string]int64{
		"documents":  docs,
		"indexed":    indexed,
		"failed":     failed,
		"processing": processing,
		"chunks":     chunks,
		"bytes":      bytes,
	}, nil
}

func versionScanTargets(v *domain.DocumentVersion) []any {
	return []any{
		&v.ID, &v.DocumentID, &v.OrganizationID, &v.WorkspaceID, &v.Version,
		&v.ContentHash, &v.SizeBytes, &v.StorageKey, &v.Status, &v.StatusDetail,
		&v.PageCount, &v.Parser, &v.OCRApplied, &v.IndexedAt, &v.CreatedAt, &v.UpdatedAt,
	}
}

func nonEmpty(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
