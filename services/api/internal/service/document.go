package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/agentclient"
	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/objectstore"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
	"github.com/sina-33/agentos/services/api/internal/repo"
)

// DocumentIngestor is the agent runtime as this service needs it.
type DocumentIngestor interface {
	Ingest(ctx context.Context, req agentclient.IngestRequest) (*agentclient.Ack, error)
}

// DocumentService owns the upload lifecycle: validation, storage, versioning
// and handing the bytes to the agent runtime for indexing.
//
// It deliberately does not parse anything. Parsing, OCR, chunking and
// embedding belong to the runtime that owns the model and parser dependencies;
// duplicating any of it here would mean two implementations that drift.
type DocumentService struct {
	db      *pg.DB
	docs    *repo.DocumentRepo
	usage   *repo.UsageRepo
	store   objectstore.Store
	agent   DocumentIngestor
	audit   Auditor
	log     *slog.Logger
	maxSize int64
}

func NewDocumentService(
	db *pg.DB,
	store objectstore.Store,
	agent DocumentIngestor,
	audit Auditor,
	log *slog.Logger,
	maxSize int64,
) *DocumentService {
	return &DocumentService{
		db:      db,
		docs:    repo.NewDocumentRepo(db.Pool()),
		usage:   repo.NewUsageRepo(db.Pool()),
		store:   store,
		agent:   agent,
		audit:   audit,
		log:     log,
		maxSize: maxSize,
	}
}

// acceptedTypes is the ingestion allowlist, keyed by extension. A file is
// accepted on its extension and its declared MIME type agreeing with this
// table; the runtime's parsers then sniff the actual bytes, so a renamed
// executable fails at parse rather than being indexed.
var acceptedTypes = map[string]struct {
	mime    string
	aliases []string
}{
	".pdf": {"application/pdf", []string{"application/pdf", "application/x-pdf"}},
	".docx": {"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		[]string{"application/vnd.openxmlformats-officedocument.wordprocessingml.document", "application/zip"}},
	".txt": {"text/plain", []string{"text/plain"}},
	".md":  {"text/markdown", []string{"text/markdown", "text/plain", "text/x-markdown"}},
	".csv": {"text/csv", []string{"text/csv", "text/plain", "application/csv", "application/vnd.ms-excel"}},
}

// AcceptedExtensions lists what the knowledge base ingests, for the UI.
func AcceptedExtensions() []string {
	return []string{".pdf", ".docx", ".txt", ".md", ".csv"}
}

type UploadInput struct {
	Filename    string
	ContentType string
	Size        int64
	Body        io.Reader
}

type UploadResult struct {
	Document  *domain.Document
	Version   *domain.DocumentVersion
	Duplicate bool
}

// Upload validates, stores and queues a file for indexing.
//
// Reading the body into memory is a deliberate choice at this size ceiling
// (50 MiB by default): the content hash must be known before the object is
// written so a duplicate costs neither storage nor an embedding bill, and
// hashing a stream twice would mean either buffering it anyway or reading the
// object back out of storage.
func (s *DocumentService) Upload(ctx context.Context, user *domain.User, scope Scope, in UploadInput) (*UploadResult, error) {
	if err := scope.Require(domain.PermDocumentWrite); err != nil {
		return nil, err
	}

	filename, err := SanitizeFilename(in.Filename)
	if err != nil {
		return nil, err
	}
	mime, err := resolveMIME(filename, in.ContentType)
	if err != nil {
		return nil, err
	}
	if in.Size > s.maxSize {
		return nil, domain.Invalid("file_too_large",
			fmt.Sprintf("That file is larger than the %d MB limit.", s.maxSize>>20))
	}

	// LimitReader at max+1 so a body that lied about its declared length is
	// rejected instead of silently truncated into the index.
	data, err := io.ReadAll(io.LimitReader(in.Body, s.maxSize+1))
	if err != nil {
		return nil, domain.Invalid("upload_read_failed", "The upload could not be read.").Wrap(err)
	}
	if int64(len(data)) > s.maxSize {
		return nil, domain.Invalid("file_too_large",
			fmt.Sprintf("That file is larger than the %d MB limit.", s.maxSize>>20))
	}
	if len(data) == 0 {
		return nil, domain.Invalid("empty_file", "That file is empty.")
	}

	hash := objectstore.Sum256(data)

	// An identical file already in this workspace is a no-op, not an error the
	// user has to think about: return the version they already have.
	if existing, err := s.docs.ByHash(ctx, scope.Workspace.ID, hash); err == nil {
		doc, docErr := s.docs.ByID(ctx, scope.Workspace.ID, existing.DocumentID)
		if docErr == nil {
			return &UploadResult{Document: doc, Version: existing, Duplicate: true}, nil
		}
	} else if !isNotFound(err) {
		return nil, err
	}

	var doc *domain.Document
	var version *domain.DocumentVersion

	err = s.db.InTx(ctx, func(tx pg.Pool) error {
		docs := s.docs.WithTx(tx)

		// Same filename means a new version of the same document, so evidence
		// already cited against version 1 keeps pointing at version 1.
		found, err := docs.ByFilename(ctx, scope.Workspace.ID, filename)
		switch {
		case err == nil:
			doc = found
		case isNotFound(err):
			doc = &domain.Document{
				OrganizationID: scope.Workspace.OrganizationID,
				WorkspaceID:    scope.Workspace.ID,
				Filename:       filename,
				MimeType:       mime,
				SourceType:     "upload",
				CreatedBy:      &user.ID,
			}
			if err := docs.CreateDocument(ctx, doc); err != nil {
				return err
			}
		default:
			return err
		}

		version = &domain.DocumentVersion{
			DocumentID:     doc.ID,
			OrganizationID: scope.Workspace.OrganizationID,
			WorkspaceID:    scope.Workspace.ID,
			ContentHash:    hash,
			SizeBytes:      int64(len(data)),
			// The key embeds the version number, which the insert assigns, so
			// it is written back immediately below.
			StorageKey: "",
		}
		if err := docs.CreateVersion(ctx, version); err != nil {
			return err
		}
		version.StorageKey = objectstore.DocumentKey(
			scope.Workspace.OrganizationID, scope.Workspace.ID, doc.ID, version.Version, filename)
		return docs.UpdateStorageKey(ctx, version.ID, version.StorageKey)
	})
	if err != nil {
		return nil, err
	}

	// Storage write happens after the metadata commit so an orphaned object is
	// impossible; the reverse — a row with no object — is visible as a failed
	// version and is recoverable by re-uploading.
	putCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if err := s.store.Put(putCtx, version.StorageKey, bytes.NewReader(data),
		int64(len(data)), mime); err != nil {
		s.log.ErrorContext(ctx, "upload: object storage write failed",
			"document_version_id", version.ID, "error", err)
		_ = s.docs.SetStatus(putCtx, version.ID, domain.DocFailed,
			"The file could not be stored. Please try uploading it again.")
		return nil, domain.Unavailable("storage_unavailable",
			"File storage is temporarily unavailable. Please try again.").Wrap(err)
	}

	s.audit.Record(ctx, AuditEntry{
		OrganizationID: &scope.Workspace.OrganizationID,
		WorkspaceID:    &scope.Workspace.ID,
		ActorUserID:    &user.ID,
		Action:         "document.uploaded",
		ResourceType:   "document_version",
		ResourceID:     version.ID.String(),
		Metadata: map[string]any{
			"filename": filename,
			"version":  version.Version,
			"bytes":    version.SizeBytes,
		},
	})
	if err := s.usage.Record(ctx, scope.Workspace.OrganizationID, &scope.Workspace.ID, nil,
		"document_bytes", "", version.SizeBytes); err != nil {
		s.log.WarnContext(ctx, "usage: document bytes not recorded", "error", err)
	}

	s.dispatchIngest(ctx, scope, doc, version)
	return &UploadResult{Document: doc, Version: version}, nil
}

// Reindex re-runs ingestion for the newest version of a document, which is how
// a failed parse is retried and how a workspace is re-indexed under a new
// embedding model.
func (s *DocumentService) Reindex(ctx context.Context, user *domain.User, scope Scope, documentID uuid.UUID) (*domain.DocumentVersion, error) {
	if err := scope.Require(domain.PermDocumentWrite); err != nil {
		return nil, err
	}
	doc, err := s.docs.ByID(ctx, scope.Workspace.ID, documentID)
	if err != nil {
		return nil, err
	}
	version, err := s.docs.LatestVersion(ctx, scope.Workspace.ID, documentID)
	if err != nil {
		return nil, err
	}
	if err := s.docs.SetStatus(ctx, version.ID, domain.DocPending, ""); err != nil {
		return nil, err
	}
	version.Status = domain.DocPending
	version.StatusDetail = ""

	s.audit.Record(ctx, AuditEntry{
		OrganizationID: &scope.Workspace.OrganizationID,
		WorkspaceID:    &scope.Workspace.ID,
		ActorUserID:    &user.ID,
		Action:         "document.reindexed",
		ResourceType:   "document_version",
		ResourceID:     version.ID.String(),
	})
	s.dispatchIngest(ctx, scope, doc, version)
	return version, nil
}

// dispatchIngest hands the version to the runtime. It is detached from the
// request context: the user's connection closing must not cancel indexing that
// has already been accepted and paid for in storage.
func (s *DocumentService) dispatchIngest(ctx context.Context, scope Scope, doc *domain.Document, version *domain.DocumentVersion) {
	dispatchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	// The runtime holds no storage credentials. It gets a URL scoped to this
	// one object, valid for long enough to fetch a large PDF and no longer.
	url, err := s.store.PresignGet(dispatchCtx, version.StorageKey, 30*time.Minute)
	if err != nil {
		s.log.ErrorContext(ctx, "ingest: presign failed", "error", err)
		_ = s.docs.SetStatus(dispatchCtx, version.ID, domain.DocFailed,
			"The stored file could not be made available for indexing.")
		return
	}

	_, err = s.agent.Ingest(dispatchCtx, agentclient.IngestRequest{
		DocumentVersionID: version.ID,
		OrganizationID:    scope.Workspace.OrganizationID,
		WorkspaceID:       scope.Workspace.ID,
		Filename:          doc.Filename,
		MimeType:          doc.MimeType,
		SizeBytes:         version.SizeBytes,
		ContentHash:       objectstore.HashHex(version.ContentHash),
		SourceURL:         url,
	})
	if err != nil {
		s.log.ErrorContext(ctx, "ingest: runtime rejected document",
			"document_version_id", version.ID, "error", err)
		_ = s.docs.SetStatus(dispatchCtx, version.ID, domain.DocFailed,
			"Indexing could not be started. The document is stored; retry indexing from the document list.")
		version.Status = domain.DocFailed
	}
}

func (s *DocumentService) List(ctx context.Context, scope Scope, limit, offset int) ([]domain.Document, int, error) {
	if err := scope.Require(domain.PermDocumentRead); err != nil {
		return nil, 0, err
	}
	return s.docs.List(ctx, scope.Workspace.ID, limit, offset)
}

func (s *DocumentService) Get(ctx context.Context, scope Scope, documentID uuid.UUID) (*domain.Document, []domain.DocumentVersion, error) {
	if err := scope.Require(domain.PermDocumentRead); err != nil {
		return nil, nil, err
	}
	doc, err := s.docs.ByID(ctx, scope.Workspace.ID, documentID)
	if err != nil {
		return nil, nil, err
	}
	versions, err := s.docs.Versions(ctx, documentID)
	if err != nil {
		return nil, nil, err
	}
	if len(versions) > 0 {
		doc.LatestVersion = &versions[0]
	}
	return doc, versions, nil
}

func (s *DocumentService) Stats(ctx context.Context, scope Scope) (map[string]int64, error) {
	if err := scope.Require(domain.PermDocumentRead); err != nil {
		return nil, err
	}
	return s.docs.Stats(ctx, scope.Workspace.ID)
}

// Download opens the original bytes of a document version.
func (s *DocumentService) Download(ctx context.Context, scope Scope, documentID uuid.UUID, versionID *uuid.UUID) (io.ReadCloser, *domain.Document, *domain.DocumentVersion, error) {
	if err := scope.Require(domain.PermDocumentRead); err != nil {
		return nil, nil, nil, err
	}
	doc, err := s.docs.ByID(ctx, scope.Workspace.ID, documentID)
	if err != nil {
		return nil, nil, nil, err
	}

	var version *domain.DocumentVersion
	if versionID != nil {
		version, err = s.docs.VersionByID(ctx, scope.Workspace.ID, *versionID)
	} else {
		version, err = s.docs.LatestVersion(ctx, scope.Workspace.ID, documentID)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	// Belt and braces: a version id from another document in the same
	// workspace would otherwise download under the wrong filename.
	if version.DocumentID != doc.ID {
		return nil, nil, nil, domain.NotFound("version_not_found", "That document version does not exist.")
	}

	body, _, err := s.store.Get(ctx, version.StorageKey)
	if errors.Is(err, objectstore.ErrNotFound) {
		return nil, nil, nil, domain.NotFound("file_missing", "The stored file is no longer available.")
	}
	if err != nil {
		return nil, nil, nil, domain.Unavailable("storage_unavailable",
			"File storage is temporarily unavailable.").Wrap(err)
	}
	return body, doc, version, nil
}

// Delete removes a document from retrieval. Chunks are retained so citations
// in already-finished missions still resolve; the retrieval queries filter on
// deleted_at, so the document stops being searchable immediately.
func (s *DocumentService) Delete(ctx context.Context, user *domain.User, scope Scope, documentID uuid.UUID) error {
	if err := scope.Require(domain.PermDocumentDelete); err != nil {
		return err
	}
	if err := s.docs.SoftDelete(ctx, scope.Workspace.ID, documentID); err != nil {
		return err
	}
	s.audit.Record(ctx, AuditEntry{
		OrganizationID: &scope.Workspace.OrganizationID,
		WorkspaceID:    &scope.Workspace.ID,
		ActorUserID:    &user.ID,
		Action:         "document.deleted",
		ResourceType:   "document",
		ResourceID:     documentID.String(),
	})
	return nil
}

// SanitizeFilename reduces a user-supplied name to something safe to store,
// display and put in a Content-Disposition header.
//
// Directory components are dropped rather than escaped: an upload has no
// legitimate reason to carry a path, and stripping is unambiguous where
// escaping invites a second opinion about what "safe" means.
func SanitizeFilename(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", domain.Invalid("missing_filename", "The upload has no filename.")
	}
	if !utf8.ValidString(name) {
		return "", domain.Invalid("invalid_filename", "That filename is not valid text.")
	}
	// Both separators, because a Windows client sends backslashes and the
	// server may not be on Windows.
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	name = strings.TrimLeft(name, ".")

	var b strings.Builder
	for _, r := range name {
		switch {
		case unicode.IsControl(r):
			// Dropped: control characters in a filename exist to confuse a
			// display or a header, never to describe a document.
		case strings.ContainsRune(`/\:*?"<>|`, r):
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	name = strings.TrimSpace(b.String())
	if name == "" || name == "." || name == ".." {
		return "", domain.Invalid("invalid_filename", "That filename cannot be used.")
	}
	if utf8.RuneCountInString(name) > 200 {
		return "", domain.Invalid("filename_too_long", "That filename is too long.")
	}
	return name, nil
}

// resolveMIME accepts a file only when its extension is on the allowlist and
// the declared content type is consistent with it. The stored MIME type is the
// canonical one for the extension, never the client's string, so a header
// cannot smuggle a rendering hint into the UI later.
func resolveMIME(filename, declared string) (string, error) {
	ext := strings.ToLower(filepath.Ext(filename))
	entry, ok := acceptedTypes[ext]
	if !ok {
		return "", domain.Invalid("unsupported_file_type",
			"AgentOS indexes PDF, DOCX, TXT, Markdown and CSV files.").
			WithField("filename", "unsupported_type")
	}

	declared = strings.ToLower(strings.TrimSpace(strings.Split(declared, ";")[0]))
	if declared == "" || declared == "application/octet-stream" {
		// Browsers send octet-stream for types they do not recognise; the
		// extension is the stronger signal and the parser is the real check.
		return entry.mime, nil
	}
	for _, alias := range entry.aliases {
		if declared == alias {
			return entry.mime, nil
		}
	}
	return "", domain.Invalid("content_type_mismatch",
		"The file's content type does not match its extension.").
		WithField("content_type", "mismatch")
}
