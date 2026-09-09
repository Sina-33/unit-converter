package repo

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
)

// EvidenceRepo reads the citable record behind a mission's conclusions: the
// passages it drew on, the claims it made, and how each claim fared against
// that evidence.
type EvidenceRepo struct{ db pg.Pool }

func NewEvidenceRepo(db pg.Pool) *EvidenceRepo { return &EvidenceRepo{db: db} }

const evidenceColumns = `id, mission_id, workspace_id, source_kind, chunk_id, document_id,
	document_version_id, COALESCE(filename, ''), page_start, page_end, COALESCE(section, ''),
	excerpt, COALESCE(url, ''), COALESCE(title, ''), published_at, retrieval_score, created_at`

func (r *EvidenceRepo) ListForMission(ctx context.Context, workspaceID, missionID uuid.UUID) ([]domain.Evidence, error) {
	rows, err := r.db.Query(ctx,
		`SELECT `+evidenceColumns+` FROM evidence
		 WHERE mission_id = $1 AND workspace_id = $2
		 ORDER BY created_at, id`, missionID, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("repo: list evidence: %w", err)
	}
	defer rows.Close()

	out := []domain.Evidence{}
	for rows.Next() {
		var e domain.Evidence
		if err := rows.Scan(&e.ID, &e.MissionID, &e.WorkspaceID, &e.SourceKind, &e.ChunkID,
			&e.DocumentID, &e.DocumentVersionID, &e.Filename, &e.PageStart, &e.PageEnd,
			&e.Section, &e.Excerpt, &e.URL, &e.Title, &e.PublishedAt,
			&e.RetrievalScore, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("repo: scan evidence: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (r *EvidenceRepo) ByID(ctx context.Context, workspaceID, evidenceID uuid.UUID) (*domain.Evidence, error) {
	var e domain.Evidence
	err := r.db.QueryRow(ctx,
		`SELECT `+evidenceColumns+` FROM evidence WHERE id = $1 AND workspace_id = $2`,
		evidenceID, workspaceID,
	).Scan(&e.ID, &e.MissionID, &e.WorkspaceID, &e.SourceKind, &e.ChunkID,
		&e.DocumentID, &e.DocumentVersionID, &e.Filename, &e.PageStart, &e.PageEnd,
		&e.Section, &e.Excerpt, &e.URL, &e.Title, &e.PublishedAt,
		&e.RetrievalScore, &e.CreatedAt)
	if pg.IsNoRows(err) {
		return nil, domain.NotFound("evidence_not_found", "That evidence record does not exist.")
	}
	if err != nil {
		return nil, fmt.Errorf("repo: evidence by id: %w", err)
	}
	return &e, nil
}

// Claims returns each claim with its latest verification. A claim with no
// verification row is reported as insufficient_evidence rather than as
// verified: the absence of a check is not a pass.
func (r *EvidenceRepo) Claims(ctx context.Context, workspaceID, missionID uuid.UUID) ([]domain.Claim, error) {
	rows, err := r.db.Query(ctx, `
		SELECT c.id, c.mission_id, c.text, c.importance, c.created_at,
		       cv.id, cv.state, COALESCE(cv.rationale, ''), cv.confidence, cv.created_at,
		       COALESCE(
		           (SELECT array_agg(ce.evidence_id) FROM claim_evidence ce
		            WHERE ce.claim_verification_id = cv.id),
		           '{}'::uuid[])
		FROM claims c
		JOIN missions m ON m.id = c.mission_id
		LEFT JOIN LATERAL (
			SELECT * FROM claim_verifications v
			WHERE v.claim_id = c.id
			ORDER BY v.created_at DESC
			LIMIT 1
		) cv ON TRUE
		WHERE c.mission_id = $1 AND m.workspace_id = $2
		ORDER BY c.created_at, c.id`, missionID, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("repo: list claims: %w", err)
	}
	defer rows.Close()

	out := []domain.Claim{}
	for rows.Next() {
		var c domain.Claim
		var verificationID *uuid.UUID
		var state *string
		var rationale string
		var confidence *float64
		var verifiedAt *time.Time
		var evidenceIDs []uuid.UUID
		if err := rows.Scan(&c.ID, &c.MissionID, &c.Text, &c.Importance, &c.CreatedAt,
			&verificationID, &state, &rationale, &confidence, &verifiedAt,
			&evidenceIDs); err != nil {
			return nil, fmt.Errorf("repo: scan claim: %w", err)
		}
		c.Verification = verificationID
		c.Rationale = rationale
		c.Confidence = confidence
		c.EvidenceIDs = evidenceIDs
		c.VerifiedAt = verifiedAt
		if state != nil {
			c.State = domain.VerificationState(*state)
		} else {
			c.State = domain.InsufficientEvidence
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
