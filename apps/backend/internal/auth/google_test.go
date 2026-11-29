package auth_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/choiruladamm/mibu/apps/backend/internal/auth"
)

const (
	testIOSClientID     = "ios-client"
	testAndroidClientID = "android-client"
)

type testJWTClaims struct {
	Issuer        string `json:"iss"`
	Subject       string `json:"sub"`
	Audience      string `json:"aud"`
	Expiry        int64  `json:"exp"`
	IssuedAt      int64  `json:"iat"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
}

func defaultTestClaims(now time.Time, sub, aud, email string) testJWTClaims {
	return testJWTClaims{
		Issuer:        auth.GoogleIssuer,
		Subject:       sub,
		Audience:      aud,
		Expiry:        now.Add(time.Hour).Unix(),
		IssuedAt:      now.Unix(),
		Email:         email,
		EmailVerified: true,
	}
}

func TestNewOIDCVerifier(t *testing.T) {
	t.Parallel()

	const (
		defaultSub   = "google-sub-1"
		defaultEmail = "user@example.com"
	)

	key := generateTestRSAKey(t)
	otherKey := generateTestRSAKey(t)
	verifier := newTestGoogleVerifier(t, &key.PublicKey, []string{testIOSClientID, testAndroidClientID})
	now := time.Now()

	expiredClaims := defaultTestClaims(now, defaultSub, testIOSClientID, defaultEmail)
	expiredClaims.Expiry = now.Add(-time.Minute).Unix()
	expiredClaims.IssuedAt = now.Add(-time.Hour).Unix()

	unverifiedClaims := defaultTestClaims(now, defaultSub, testIOSClientID, defaultEmail)
	unverifiedClaims.EmailVerified = false

	wrongIssuerClaims := defaultTestClaims(now, defaultSub, testIOSClientID, defaultEmail)
	wrongIssuerClaims.Issuer = "https://evil.example.com"

	tests := []struct {
		name      string
		signKey   *rsa.PrivateKey
		claims    testJWTClaims
		wantErr   bool
		wantSub   string
		wantEmail string
	}{
		{
			name:      "valid ios audience",
			signKey:   key,
			claims:    defaultTestClaims(now, defaultSub, testIOSClientID, "User@Example.com"),
			wantSub:   defaultSub,
			wantEmail: defaultEmail,
		},
		{
			name:      "valid android audience",
			signKey:   key,
			claims:    defaultTestClaims(now, "google-sub-2", testAndroidClientID, "android@example.com"),
			wantSub:   "google-sub-2",
			wantEmail: "android@example.com",
		},
		{
			name:    "wrong audience",
			signKey: key,
			claims:  defaultTestClaims(now, defaultSub, "other-client", defaultEmail),
			wantErr: true,
		},
		{
			name:    "expired token",
			signKey: key,
			claims:  expiredClaims,
			wantErr: true,
		},
		{
			name:    "email not verified",
			signKey: key,
			claims:  unverifiedClaims,
			wantErr: true,
		},
		{
			name:    "wrong issuer",
			signKey: key,
			claims:  wrongIssuerClaims,
			wantErr: true,
		},
		{
			name:    "wrong signing key",
			signKey: otherKey,
			claims:  defaultTestClaims(now, defaultSub, testIOSClientID, defaultEmail),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rawToken := signTestRS256JWT(t, tt.signKey, tt.claims)

			got, err := verifier(t.Context(), rawToken)
			if tt.wantErr {
				if !errors.Is(err, auth.ErrInvalidToken) {
					t.Fatalf("got err %v, want %v", err, auth.ErrInvalidToken)
				}

				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if got.Subject != tt.wantSub || got.Email != tt.wantEmail || got.Issuer != auth.GoogleIssuer {
				t.Errorf("got identity %+v, want sub=%q email=%q", got, tt.wantSub, tt.wantEmail)
			}
		})
	}
}

func generateTestRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}

	return key
}

func newTestGoogleVerifier(t *testing.T, pub *rsa.PublicKey, clientIDs []string) auth.TokenVerifier {
	t.Helper()

	keySet := &oidc.StaticKeySet{
		PublicKeys: []crypto.PublicKey{pub},
	}
	oidcVerifier := oidc.NewVerifier(auth.GoogleIssuer, keySet, &oidc.Config{
		SkipClientIDCheck:    true,
		SupportedSigningAlgs: []string{oidc.RS256},
	})

	return auth.NewOIDCVerifier(oidcVerifier, clientIDs)
}

func signTestRS256JWT(t *testing.T, key *rsa.PrivateKey, claims testJWTClaims) string {
	t.Helper()

	headerJSON, err := json.Marshal(map[string]string{
		"alg": "RS256",
		"typ": "JWT",
	})
	if err != nil {
		t.Fatalf("marshal jwt header: %v", err)
	}

	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal jwt payload: %v", err)
	}

	header := base64.RawURLEncoding.EncodeToString(headerJSON)
	payload := base64.RawURLEncoding.EncodeToString(payloadJSON)
	signingInput := header + "." + payload

	digest := sha256.Sum256([]byte(signingInput))

	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}

	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}
