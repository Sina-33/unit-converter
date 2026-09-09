package http

import (
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/service"
)

type documentVersionResponse struct {
	ID           string  `json:"id"`
	Version      int     `json:"version"`
	Status       string  `json:"status"`
	StatusDetail string  `json:"status_detail,omitempty"`
	SizeBytes    int64   `json:"size_bytes"`
	PageCount    *int    `json:"page_count,omitempty"`
	ChunkCount   int     `json:"chunk_count"`
	Parser       string  `json:"parser,omitempty"`
	OCRApplied   bool    `json:"ocr_applied"`
	ContentHash  string  `json:"content_hash"`
	IndexedAt    *string `json:"indexed_at,omitempty"`
	CreatedAt    string  `json:"created_at"`
}

type documentResponse struct {
	ID            string                   `json:"id"`
	Filename      string                   `json:"filename"`
	MimeType      string                   `json:"mime_type"`
	SourceType    string                   `json:"source_type"`
	CreatedAt     string                   `json:"created_at"`
	LatestVersion *documentVersionResponse `json:"latest_version,omitempty"`
}

func toDocumentVersion(v *domain.DocumentVersion) *documentVersionResponse {
	if v == nil {
		return nil
	}
	return &documentVersionResponse{
		ID:           v.ID.String(),
		Version:      v.Version,
		Status:       string(v.Status),
		StatusDetail: v.StatusDetail,
		SizeBytes:    v.SizeBytes,
		PageCount:    v.PageCount,
		ChunkCount:   v.ChunkCount,
		Parser:       v.Parser,
		OCRApplied:   v.OCRApplied,
		// Hex, and only the first bytes: enough to compare two uploads by eye,
		// not enough to be mistaken for a content-addressable handle.
		ContentHash: fmt.Sprintf("%x", v.ContentHash)[:16],
		IndexedAt:   formatTime(v.IndexedAt),
		CreatedAt:   v.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func toDocument(d *domain.Document) documentResponse {
	return documentResponse{
		ID:            d.ID.String(),
		Filename:      d.Filename,
		MimeType:      d.MimeType,
		SourceType:    d.SourceType,
		CreatedAt:     d.CreatedAt.UTC().Format(time.RFC3339),
		LatestVersion: toDocumentVersion(d.LatestVersion),
	}
}

// handleUploadDocument accepts one multipart file.
//
// The body limit is applied to the request itself, not just to the part, so a
// client cannot stream gigabytes into the multipart parser before the size
// check ever runs.
func (s *Server) handleUploadDocument(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())

	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxUploadBytes+multipartOverhead)
	// Small in-memory buffer: anything larger spills to a temp file that
	// ParseMultipartForm cleans up, so a big upload does not pin memory.
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeError(w, r, s.log, domain.Invalid("invalid_upload",
			fmt.Sprintf("The upload could not be read, or exceeds the %d MB limit.",
				s.cfg.MaxUploadBytes>>20)).Wrap(err))
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, r, s.log, domain.Invalid("missing_file",
			"Attach a file in the 'file' field."))
		return
	}
	defer func() { _ = file.Close() }()

	result, err := s.documents.Upload(r.Context(), service.UserFromContext(r.Context()), scope,
		service.UploadInput{
			Filename:    header.Filename,
			ContentType: header.Header.Get("Content-Type"),
			Size:        header.Size,
			Body:        file,
		})
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}

	status := http.StatusCreated
	if result.Duplicate {
		// 200, not 201: nothing new was created. The client shows "already in
		// your knowledge base" rather than a second row.
		status = http.StatusOK
	}
	doc := *result.Document
	doc.LatestVersion = result.Version
	writeJSON(w, status, map[string]any{
		"document":  toDocument(&doc),
		"duplicate": result.Duplicate,
	})
}

// multipartOverhead allows for the part headers and boundary around the file
// itself, so a file at exactly the limit is not rejected by its envelope.
const multipartOverhead = 1 << 20

func (s *Server) handleListDocuments(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}

	docs, total, err := s.documents.List(r.Context(), scope, limit, offset)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	out := make([]documentResponse, 0, len(docs))
	for i := range docs {
		out = append(out, toDocument(&docs[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"documents": out,
		"total":     total,
		"limit":     len(out),
		"offset":    offset,
	})
}

func (s *Server) handleGetDocument(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	id, err := uuid.Parse(chi.URLParam(r, "documentID"))
	if err != nil {
		writeError(w, r, s.log, domain.NotFound("document_not_found", "That document does not exist."))
		return
	}

	doc, versions, err := s.documents.Get(r.Context(), scope, id)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	history := make([]documentVersionResponse, 0, len(versions))
	for i := range versions {
		history = append(history, *toDocumentVersion(&versions[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"document": toDocument(doc),
		"versions": history,
	})
}

func (s *Server) handleDocumentStats(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	stats, err := s.documents.Stats(r.Context(), scope)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"stats":            stats,
		"accepted_formats": service.AcceptedExtensions(),
		"max_upload_bytes": s.cfg.MaxUploadBytes,
	})
}

func (s *Server) handleReindexDocument(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	id, err := uuid.Parse(chi.URLParam(r, "documentID"))
	if err != nil {
		writeError(w, r, s.log, domain.NotFound("document_not_found", "That document does not exist."))
		return
	}
	version, err := s.documents.Reindex(r.Context(), service.UserFromContext(r.Context()), scope, id)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"version": toDocumentVersion(version)})
}

func (s *Server) handleDeleteDocument(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	id, err := uuid.Parse(chi.URLParam(r, "documentID"))
	if err != nil {
		writeError(w, r, s.log, domain.NotFound("document_not_found", "That document does not exist."))
		return
	}
	if err := s.documents.Delete(r.Context(), service.UserFromContext(r.Context()), scope, id); err != nil {
		writeError(w, r, s.log, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDownloadDocument(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	id, err := uuid.Parse(chi.URLParam(r, "documentID"))
	if err != nil {
		writeError(w, r, s.log, domain.NotFound("document_not_found", "That document does not exist."))
		return
	}
	var versionID *uuid.UUID
	if raw := r.URL.Query().Get("version_id"); raw != "" {
		parsed, err := uuid.Parse(raw)
		if err != nil {
			writeError(w, r, s.log, domain.NotFound("version_not_found", "That version does not exist."))
			return
		}
		versionID = &parsed
	}

	body, doc, version, err := s.documents.Download(r.Context(), scope, id, versionID)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	defer func() { _ = body.Close() }()

	writeAttachment(w, doc.Filename, doc.MimeType, version.SizeBytes)
	if _, err := io.Copy(w, body); err != nil {
		// The status line is long gone; the client sees a truncated download.
		s.log.WarnContext(r.Context(), "download interrupted", "document_id", doc.ID, "error", err)
	}
}

// writeAttachment sets download headers. The filename is sent both as a plain
// ASCII fallback and RFC 5987-encoded, so a non-Latin filename survives, and
// nosniff prevents the browser from re-interpreting the declared type.
func writeAttachment(w http.ResponseWriter, filename, mimeType string, size int64) {
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	w.Header().Set("Content-Disposition",
		mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	w.WriteHeader(http.StatusOK)
}
