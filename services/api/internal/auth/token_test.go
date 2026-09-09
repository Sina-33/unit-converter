package auth

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func TestAccessTokenRoundTrip(t *testing.T) {
	iss := NewTokenIssuer(testSecret, time.Minute, time.Hour)
	uid := uuid.New()
	tok, exp, err := iss.IssueAccess(uid, "a@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !exp.After(time.Now()) {
		t.Fatal("token already expired")
	}
	claims, err := iss.ParseAccess(tok)
	if err != nil {
		t.Fatal(err)
	}
	if claims.UserID != uid || claims.Email != "a@example.com" {
		t.Fatalf("claims round-trip mismatch: %+v", claims)
	}
}

func TestExpiredTokenRejected(t *testing.T) {
	iss := NewTokenIssuer(testSecret, time.Minute, time.Hour)
	iss.now = func() time.Time { return time.Now().Add(-2 * time.Hour) }
	tok, _, err := iss.IssueAccess(uuid.New(), "a@example.com")
	if err != nil {
		t.Fatal(err)
	}
	iss.now = time.Now
	if _, err := iss.ParseAccess(tok); err == nil {
		t.Fatal("expired token accepted")
	}
}

func TestForeignSignatureRejected(t *testing.T) {
	a := NewTokenIssuer(testSecret, time.Minute, time.Hour)
	b := NewTokenIssuer("ffffffffffffffffffffffffffffffff", time.Minute, time.Hour)
	tok, _, _ := a.IssueAccess(uuid.New(), "a@example.com")
	if _, err := b.ParseAccess(tok); err == nil {
		t.Fatal("token signed with another secret was accepted")
	}
}

// An attacker must not be able to strip the signature by switching alg to none.
func TestAlgNoneRejected(t *testing.T) {
	iss := NewTokenIssuer(testSecret, time.Minute, time.Hour)
	claims := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "agentos",
			Subject:   uuid.NewString(),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
		UserID: uuid.New(),
	}
	unsigned, err := jwt.NewWithClaims(jwt.SigningMethodNone, claims).
		SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := iss.ParseAccess(unsigned); err == nil {
		t.Fatal("alg=none token accepted")
	}
}

func TestRefreshTokenHashingAndFamilies(t *testing.T) {
	iss := NewTokenIssuer(testSecret, time.Minute, time.Hour)
	first, err := iss.NewRefreshToken(uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.FamilyID == uuid.Nil {
		t.Fatal("a new token must start a rotation family")
	}
	if strings.Contains(string(first.Hash), first.Raw) {
		t.Fatal("hash leaks the raw token")
	}
	rotated, _ := iss.NewRefreshToken(first.FamilyID)
	if rotated.FamilyID != first.FamilyID {
		t.Fatal("rotation must preserve the family id")
	}
	if rotated.Raw == first.Raw {
		t.Fatal("rotation reissued the same token")
	}
	if string(HashRefreshToken(first.Raw)) != string(first.Hash) {
		t.Fatal("HashRefreshToken is not deterministic with issuance")
	}
}
