// Package service holds application services: the layer that enforces
// authorization, orchestrates repositories and owns transactions.
package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/auth"
	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
	"github.com/sina-33/agentos/services/api/internal/repo"
)

// Auditor records security-relevant actions. Defined here as an interface so
// the auth service does not depend on the audit implementation.
type Auditor interface {
	Record(ctx context.Context, e AuditEntry)
}

type AuditEntry struct {
	OrganizationID *uuid.UUID
	WorkspaceID    *uuid.UUID
	ActorUserID    *uuid.UUID
	Action         string
	ResourceType   string
	ResourceID     string
	RequestID      string
	Metadata       map[string]any
}

type AuthService struct {
	db      *pg.DB
	users   *repo.UserRepo
	tenancy *repo.TenancyRepo
	tokens  *auth.TokenIssuer
	audit   Auditor
	now     func() time.Time
}

func NewAuthService(db *pg.DB, tokens *auth.TokenIssuer, audit Auditor) *AuthService {
	return &AuthService{
		db:      db,
		users:   repo.NewUserRepo(db.Pool()),
		tenancy: repo.NewTenancyRepo(db.Pool()),
		tokens:  tokens,
		audit:   audit,
		now:     time.Now,
	}
}

type TokenPair struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
	User         *domain.User
}

type RegisterInput struct {
	Email       string
	Password    string
	DisplayName string
	OrgName     string
	UserAgent   string
}

var emailRE = regexp.MustCompile(`^[^@\s]+@[^@\s.]+(\.[^@\s.]+)+$`)

// Register provisions a user, their organization and a default workspace in a
// single transaction: a half-created tenant would leave the user unable to do
// anything and unable to retry with the same email.
func (s *AuthService) Register(ctx context.Context, in RegisterInput) (*TokenPair, error) {
	email := strings.TrimSpace(strings.ToLower(in.Email))
	if !emailRE.MatchString(email) {
		return nil, domain.Invalid("invalid_email", "Enter a valid email address.").WithField("email", "invalid")
	}
	if err := validatePassword(in.Password); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.DisplayName)
	if name == "" {
		name = strings.Split(email, "@")[0]
	}
	orgName := strings.TrimSpace(in.OrgName)
	if orgName == "" {
		orgName = name + "'s Organization"
	}

	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		return nil, fmt.Errorf("service: hash password: %w", err)
	}

	user := &domain.User{Email: email, PasswordHash: hash, DisplayName: name}
	var org *domain.Organization

	err = s.db.InTx(ctx, func(tx pg.Pool) error {
		if err := s.users.WithTx(tx).Create(ctx, user); err != nil {
			return err
		}
		tenancy := s.tenancy.WithTx(tx)
		org = &domain.Organization{Slug: uniqueSlug(orgName), Name: orgName}
		if err := tenancy.CreateOrganization(ctx, org); err != nil {
			return err
		}
		if err := tenancy.AddMember(ctx, org.ID, user.ID, domain.RoleOwner); err != nil {
			return err
		}
		ws := &domain.Workspace{
			OrganizationID: org.ID,
			Slug:           "default",
			Name:           "Default Workspace",
			Settings:       domain.WorkspaceSettings{RequireApprovalForExternal: true},
		}
		return tenancy.CreateWorkspace(ctx, ws)
	})
	if err != nil {
		return nil, err
	}

	s.audit.Record(ctx, AuditEntry{
		OrganizationID: &org.ID, ActorUserID: &user.ID,
		Action: "user.registered", ResourceType: "user", ResourceID: user.ID.String(),
	})
	return s.issuePair(ctx, user, uuid.Nil, in.UserAgent)
}

// Login verifies credentials. Both a missing account and a bad password return
// the same error after comparable work, so the endpoint cannot be used to
// enumerate registered emails.
func (s *AuthService) Login(ctx context.Context, email, password, userAgent string) (*TokenPair, error) {
	invalid := domain.Unauthorized("invalid_credentials", "Incorrect email or password.")

	user, err := s.users.ByEmail(ctx, strings.TrimSpace(strings.ToLower(email)))
	if err != nil {
		var de *domain.Error
		if errors.As(err, &de) && de.Kind == domain.KindNotFound {
			// Spend comparable time so timing does not reveal existence.
			_, _ = auth.HashPassword(password)
			return nil, invalid
		}
		return nil, err
	}
	ok, err := auth.VerifyPassword(password, user.PasswordHash)
	if err != nil {
		return nil, fmt.Errorf("service: verify password: %w", err)
	}
	if !ok || !user.IsActive {
		return nil, invalid
	}

	now := s.now()
	if err := s.users.TouchLogin(ctx, user.ID, now); err != nil {
		return nil, err
	}
	s.audit.Record(ctx, AuditEntry{
		ActorUserID: &user.ID, Action: "user.login",
		ResourceType: "user", ResourceID: user.ID.String(),
	})
	return s.issuePair(ctx, user, uuid.Nil, userAgent)
}

// Refresh rotates a refresh token. Presenting a token that was already rotated
// or revoked is treated as theft: the whole family is invalidated, which logs
// out both the attacker and the legitimate holder.
func (s *AuthService) Refresh(ctx context.Context, raw, userAgent string) (*TokenPair, error) {
	expired := domain.Unauthorized("invalid_refresh_token", "Your session has expired. Please sign in again.")
	hash := auth.HashRefreshToken(raw)

	var pair *TokenPair
	var reuse *repo.StoredRefreshToken
	err := s.db.InTx(ctx, func(tx pg.Pool) error {
		sessions := repo.NewSessionRepo(tx)
		stored, err := sessions.FindRefresh(ctx, hash)
		if err != nil {
			return err
		}
		if stored.RevokedAt != nil {
			// Revoking the family here would be undone by this transaction's
			// rollback, so record what to revoke and do it after unwinding.
			reuse = stored
			return expired
		}
		if s.now().After(stored.ExpiresAt) {
			return expired
		}
		user, err := s.users.WithTx(tx).ByID(ctx, stored.UserID)
		if err != nil {
			return err
		}
		if !user.IsActive {
			return expired
		}
		if err := sessions.RevokeToken(ctx, stored.ID); err != nil {
			return err
		}
		pair, err = s.issuePairTx(ctx, tx, user, stored.FamilyID, userAgent)
		return err
	})
	if reuse != nil {
		// A token that was already rotated came back: treat it as stolen and
		// invalidate the whole chain, logging out attacker and user alike.
		// A detached context ensures this lands even if the caller went away.
		revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if rErr := repo.NewSessionRepo(s.db.Pool()).RevokeFamily(revokeCtx, reuse.FamilyID); rErr != nil {
			return nil, fmt.Errorf("service: revoke reused token family: %w", rErr)
		}
		s.audit.Record(ctx, AuditEntry{
			ActorUserID: &reuse.UserID, Action: "auth.refresh_token_reuse_detected",
			ResourceType: "refresh_token_family", ResourceID: reuse.FamilyID.String(),
		})
	}
	if err != nil {
		return nil, err
	}
	return pair, nil
}

// Logout revokes the presented token's family. An unknown token is a no-op:
// logging out is idempotent and must not report whether a token existed.
func (s *AuthService) Logout(ctx context.Context, raw string) error {
	sessions := repo.NewSessionRepo(s.db.Pool())
	stored, err := sessions.FindRefresh(ctx, auth.HashRefreshToken(raw))
	if err != nil {
		var de *domain.Error
		if errors.As(err, &de) && de.Kind == domain.KindUnauthorized {
			return nil
		}
		return err
	}
	return sessions.RevokeFamily(ctx, stored.FamilyID)
}

func (s *AuthService) issuePair(ctx context.Context, user *domain.User, family uuid.UUID, userAgent string) (*TokenPair, error) {
	return s.issuePairTx(ctx, s.db.Pool(), user, family, userAgent)
}

func (s *AuthService) issuePairTx(ctx context.Context, tx pg.Pool, user *domain.User, family uuid.UUID, userAgent string) (*TokenPair, error) {
	access, exp, err := s.tokens.IssueAccess(user.ID, user.Email)
	if err != nil {
		return nil, err
	}
	refresh, err := s.tokens.NewRefreshToken(family)
	if err != nil {
		return nil, err
	}
	if err := repo.NewSessionRepo(tx).StoreRefresh(
		ctx, user.ID, refresh.Hash, refresh.FamilyID, refresh.ExpiresAt, userAgent); err != nil {
		return nil, err
	}
	return &TokenPair{
		AccessToken:  access,
		RefreshToken: refresh.Raw,
		ExpiresAt:    exp,
		User:         user,
	}, nil
}

// Authenticate resolves an access token to the live user record. The database
// read is what makes deactivation take effect before the token expires.
func (s *AuthService) Authenticate(ctx context.Context, raw string) (*domain.User, error) {
	claims, err := s.tokens.ParseAccess(raw)
	if err != nil {
		return nil, domain.Unauthorized("invalid_token", "Your session is no longer valid.").Wrap(err)
	}
	user, err := s.users.ByID(ctx, claims.UserID)
	if err != nil {
		return nil, domain.Unauthorized("invalid_token", "Your session is no longer valid.").Wrap(err)
	}
	if !user.IsActive {
		return nil, domain.Forbidden("account_disabled", "This account has been disabled.")
	}
	return user, nil
}

func validatePassword(p string) error {
	if n := utf8.RuneCountInString(p); n < 12 {
		return domain.Invalid("weak_password", "Password must be at least 12 characters.").
			WithField("password", "too_short")
	} else if n > 256 {
		// Bound the input so argon2 cost stays predictable.
		return domain.Invalid("weak_password", "Password must be at most 256 characters.").
			WithField("password", "too_long")
	}
	return nil
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func uniqueSlug(name string) string {
	base := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if base == "" {
		base = "org"
	}
	if len(base) > 40 {
		base = base[:40]
	}
	return base + "-" + uuid.NewString()[:8]
}
