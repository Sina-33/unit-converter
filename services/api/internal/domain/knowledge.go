package domain

import (
	"time"

	"github.com/google/uuid"
)

// DocumentStatus mirrors the document_status enum. Ingestion is a pipeline, and
// the status says which stage a version reached — including which stage failed.
type DocumentStatus string

const (
	DocPending   DocumentStatus = "pending"
	DocParsing   DocumentStatus = "parsing"
	DocChunking  DocumentStatus = "chunking"
	DocEmbedding DocumentStatus = "embedding"
	DocIndexed   DocumentStatus = "indexed"
	DocFailed    DocumentStatus = "failed"
)

func (s DocumentStatus) IsTerminal() bool { return s == DocIndexed || s == DocFailed }

type Document struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	WorkspaceID    uuid.UUID
	Filename       string
	MimeType       string
	SourceType     string
	CreatedBy      *uuid.UUID
	CreatedAt      time.Time
	UpdatedAt      time.Time

	// LatestVersion is populated by list/get reads. A document with no
	// readable version is still a document: it shows in the UI as failed
	// rather than disappearing.
	LatestVersion *DocumentVersion
}

type DocumentVersion struct {
	ID             uuid.UUID
	DocumentID     uuid.UUID
	OrganizationID uuid.UUID
	WorkspaceID    uuid.UUID
	Version        int
	ContentHash    []byte
	SizeBytes      int64
	StorageKey     string
	Status         DocumentStatus
	StatusDetail   string
	PageCount      *int
	Parser         string
	OCRApplied     bool
	ChunkCount     int
	IndexedAt      *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Evidence is one citable passage a mission relied on. It snapshots the
// excerpt and locator so a citation stays resolvable even after the underlying
// chunk is re-indexed under a new embedding model.
type Evidence struct {
	ID                uuid.UUID
	MissionID         uuid.UUID
	WorkspaceID       uuid.UUID
	SourceKind        string // internal | external
	ChunkID           *uuid.UUID
	DocumentID        *uuid.UUID
	DocumentVersionID *uuid.UUID
	Filename          string
	PageStart         *int
	PageEnd           *int
	Section           string
	Excerpt           string
	URL               string
	Title             string
	PublishedAt       *time.Time
	RetrievalScore    *float64
	CreatedAt         time.Time
}

type VerificationState string

const (
	Verified             VerificationState = "verified"
	PartiallySupported   VerificationState = "partially_supported"
	Unsupported          VerificationState = "unsupported"
	ConflictingEvidence  VerificationState = "conflicting_evidence"
	InsufficientEvidence VerificationState = "insufficient_evidence"
	HumanReviewRequired  VerificationState = "human_review_required"
)

// Claim is an assertion extracted from a deliverable, with its independent
// verification result. Claims without a verification are not shown as verified.
type Claim struct {
	ID         uuid.UUID
	MissionID  uuid.UUID
	Text       string
	Importance string
	CreatedAt  time.Time

	State        VerificationState
	Rationale    string
	Confidence   *float64
	EvidenceIDs  []uuid.UUID
	VerifiedAt   *time.Time
	Verification *uuid.UUID
}

type Report struct {
	ID           uuid.UUID
	MissionID    uuid.UUID
	WorkspaceID  uuid.UUID
	Kind         string
	Title        string
	BodyMarkdown string
	Structured   []byte
	CreatedAt    time.Time
}

type Artifact struct {
	ID          uuid.UUID
	MissionID   uuid.UUID
	WorkspaceID uuid.UUID
	ReportID    *uuid.UUID
	Filename    string
	MimeType    string
	SizeBytes   int64
	StorageKey  string
	CreatedAt   time.Time
}

// Approval is a pending or decided human-in-the-loop interrupt.
type Approval struct {
	ID           uuid.UUID
	MissionID    uuid.UUID
	InterruptID  string
	Kind         string
	Prompt       string
	Payload      []byte
	Status       string // pending | approved | rejected | edited
	DecidedBy    *uuid.UUID
	DecisionNote string
	CreatedAt    time.Time
	DecidedAt    *time.Time
}

// AgentRun is one agent's participation in a mission: the supervisor, or one
// delegation to a specialist.
type AgentRun struct {
	ID           uuid.UUID
	MissionID    uuid.UUID
	ParentID     *uuid.UUID
	AgentName    string
	AgentKind    string
	Task         string
	Status       string
	Model        string
	InputTokens  *int
	OutputTokens *int
	Error        string
	StartedAt    time.Time
	FinishedAt   *time.Time
}

type ToolCall struct {
	ID            uuid.UUID
	MissionID     uuid.UUID
	AgentRunID    *uuid.UUID
	ToolName      string
	Source        string
	Arguments     []byte
	ResultSummary string
	Status        string
	Error         string
	DurationMS    *int
	StartedAt     time.Time
	FinishedAt    *time.Time
}

// RetrievalRun is one full agentic retrieval round, kept for the RAG
// diagnostics surface: what was asked, how it was rewritten, what each index
// returned and what survived fusion.
type RetrievalRun struct {
	ID             uuid.UUID
	MissionID      *uuid.UUID
	WorkspaceID    uuid.UUID
	Round          int
	OriginalQuery  string
	RewrittenQuery string
	SubQueries     []string
	Filters        []byte
	Strategy       string
	Reranker       string
	VectorHits     int
	LexicalHits    int
	SelectedCount  int
	Sufficient     *bool
	LatencyMS      *int
	CreatedAt      time.Time

	Results []RetrievalResult
}

type RetrievalResult struct {
	ID           uuid.UUID
	ChunkID      *uuid.UUID
	Rank         int
	VectorRank   *int
	LexicalRank  *int
	VectorScore  *float64
	LexicalScore *float64
	FusionScore  float64
	RerankScore  *float64
	Selected     bool

	Filename  string
	Section   string
	PageStart *int
	Excerpt   string
}

// UsageRecord is one metered unit of consumption, used for quotas and for the
// usage surface in the product.
type UsageRecord struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	WorkspaceID    *uuid.UUID
	MissionID      *uuid.UUID
	Kind           string
	Model          string
	Quantity       int64
	CreatedAt      time.Time
}
