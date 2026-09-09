package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// Claims is the access-token payload. It deliberately carries no role or
// organization membership: authorization is re-read from the database on every
// request so a revoked membership takes effect immediately rather than at token
// expiry.
type Claims struct {
	jwt.RegisteredClaims
	UserID uuid.UUID `json:"uid"`
	Email  string    `json:"email"`
}

type TokenIssuer struct {
	secret     []byte
	accessTTL  time.Duration
	refreshTTL time.Duration
	issuer     string
	now        func() time.Time
}

func NewTokenIssuer(secret string, accessTTL, refreshTTL time.Duration) *TokenIssuer {
	return &TokenIssuer{
		secret:     []byte(secret),
		accessTTL:  accessTTL,
		refreshTTL: refreshTTL,
		issuer:     "agentos",
		now:        time.Now,
	}
}

func (t *TokenIssuer) AccessTTL() time.Duration  { return t.accessTTL }
func (t *TokenIssuer) RefreshTTL() time.Duration { return t.refreshTTL }

// IssueAccess mints a short-lived signed access token.
func (t *TokenIssuer) IssueAccess(userID uuid.UUID, email string) (string, time.Time, error) {
	now := t.now()
	exp := now.Add(t.accessTTL)
	claims := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    t.issuer,
			Subject:   userID.String(),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now.Add(-30 * time.Second)),
			ExpiresAt: jwt.NewNumericDate(exp),
			ID:        uuid.NewString(),
		},
		UserID: userID,
		Email:  email,
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(t.secret)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("auth: sign access token: %w", err)
	}
	return signed, exp, nil
}

// ParseAccess validates signature, algorithm, issuer and expiry.
func (t *TokenIssuer) ParseAccess(raw string) (*Claims, error) {
	var claims Claims
	_, err := jwt.ParseWithClaims(raw, &claims, func(tok *jwt.Token) (any, error) {
		// Pinning the method blocks alg-confusion ("none", RS256) attacks.
		if _, ok := tok.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("auth: unexpected signing method %q", tok.Header["alg"])
		}
		return t.secret, nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(t.issuer),
		jwt.WithExpirationRequired(),
	)
	if err != nil {
		return nil, fmt.Errorf("auth: parse access token: %w", err)
	}
	if claims.UserID == uuid.Nil {
		return nil, fmt.Errorf("auth: token has no subject")
	}
	return &claims, nil
}

// RefreshToken is the opaque value handed to the client. Only its hash is
// persisted, so a database disclosure does not yield usable sessions.
type RefreshToken struct {
	Raw       string
	Hash      []byte
	FamilyID  uuid.UUID
	ExpiresAt time.Time
}

// NewRefreshToken generates a 256-bit random token in the given rotation family.
// Pass uuid.Nil to start a new family.
func (t *TokenIssuer) NewRefreshToken(family uuid.UUID) (RefreshToken, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return RefreshToken{}, fmt.Errorf("auth: read refresh token: %w", err)
	}
	if family == uuid.Nil {
		family = uuid.New()
	}
	raw := base64.RawURLEncoding.EncodeToString(buf)
	return RefreshToken{
		Raw:       raw,
		Hash:      HashRefreshToken(raw),
		FamilyID:  family,
		ExpiresAt: t.now().Add(t.refreshTTL),
	}, nil
}

// HashRefreshToken is a plain SHA-256: the token is already 256 bits of
// entropy, so a slow KDF would buy nothing against brute force.
func HashRefreshToken(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}
