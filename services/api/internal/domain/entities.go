package domain

import (
	"time"

	"github.com/google/uuid"
)

type User struct {
	ID           uuid.UUID
	Email        string
	PasswordHash string
	DisplayName  string
	IsActive     bool
	LastLoginAt  *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type Organization struct {
	ID        uuid.UUID
	Slug      string
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Membership struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	UserID         uuid.UUID
	Role           Role
	CreatedAt      time.Time
}

type WorkspaceSettings struct {
	// AllowExternalResearch gates the research sub-agent's web tools. It is a
	// server-side policy: an agent cannot grant it to itself, and no retrieved
	// document can change it.
	AllowExternalResearch bool `json:"allow_external_research"`
	// RequireApprovalForExternal forces a human-in-the-loop interrupt before
	// any outbound research call.
	RequireApprovalForExternal bool     `json:"require_approval_for_external"`
	EnabledTools               []string `json:"enabled_tools,omitempty"`
	EmbeddingModel             string   `json:"embedding_model,omitempty"`
}

type Workspace struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	Slug           string
	Name           string
	Settings       WorkspaceSettings
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type MissionStatus string

const (
	MissionQueued           MissionStatus = "queued"
	MissionPlanning         MissionStatus = "planning"
	MissionRunning          MissionStatus = "running"
	MissionAwaitingApproval MissionStatus = "awaiting_approval"
	MissionCompleted        MissionStatus = "completed"
	MissionFailed           MissionStatus = "failed"
	MissionCancelled        MissionStatus = "cancelled"
)

// IsTerminal reports whether the mission can no longer change state. Used to
// reject cancellation of finished work and to close SSE streams.
func (s MissionStatus) IsTerminal() bool {
	switch s {
	case MissionCompleted, MissionFailed, MissionCancelled:
		return true
	default:
		return false
	}
}

type MissionPolicy struct {
	AllowExternalResearch bool        `json:"allow_external_research"`
	DocumentIDs           []uuid.UUID `json:"document_ids,omitempty"`
	MaxRetrievalRounds    int         `json:"max_retrieval_rounds,omitempty"`
}

type Mission struct {
	ID              uuid.UUID
	OrganizationID  uuid.UUID
	WorkspaceID     uuid.UUID
	CreatedBy       *uuid.UUID
	Title           string
	Objective       string
	Status          MissionStatus
	StatusDetail    string
	ThreadID        string
	Policy          MissionPolicy
	IdempotencyKey  *string
	CancelRequested *time.Time
	StartedAt       *time.Time
	FinishedAt      *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type AgentEvent struct {
	ID          uuid.UUID
	MissionID   uuid.UUID
	WorkspaceID uuid.UUID
	Seq         int64
	Type        string
	AgentRunID  *uuid.UUID
	Payload     []byte
	CreatedAt   time.Time
}
