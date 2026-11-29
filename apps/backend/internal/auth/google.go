package auth

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
)

// GoogleIssuer is the OIDC issuer URL for Google Accounts.
const GoogleIssuer = "https://accounts.google.com"

// GoogleIdentity holds verified identity claims from a Google ID token.
type GoogleIdentity struct {
	Issuer  string
	Subject string
	Email   string
}

// TokenVerifier verifies a raw Google OIDC ID token and returns the verified identity.
type TokenVerifier func(ctx context.Context, rawIDToken string) (GoogleIdentity, error)

// NewGoogleVerifier discovers Google's OIDC configuration and returns a TokenVerifier
// accepting any audience listed in allowedClientIDs.
func NewGoogleVerifier(ctx context.Context, allowedClientIDs []string) (TokenVerifier, error) {
	provider, err := oidc.NewProvider(ctx, GoogleIssuer)
	if err != nil {
		return nil, fmt.Errorf("discover google oidc provider: %w", err)
	}

	verifier := provider.Verifier(&oidc.Config{
		SkipClientIDCheck: true,
	})

	return NewOIDCVerifier(verifier, allowedClientIDs), nil
}

// NewOIDCVerifier wraps an oidc.IDTokenVerifier to validate audience membership against
// allowedClientIDs and require a verified email claim.
func NewOIDCVerifier(verifier *oidc.IDTokenVerifier, allowedClientIDs []string) TokenVerifier {
	allowed := make([]string, 0, len(allowedClientIDs))
	for _, id := range allowedClientIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			allowed = append(allowed, trimmed)
		}
	}

	return func(ctx context.Context, rawIDToken string) (GoogleIdentity, error) {
		if verifier == nil || len(allowed) == 0 || strings.TrimSpace(rawIDToken) == "" {
			return GoogleIdentity{}, ErrInvalidToken
		}

		idToken, err := verifier.Verify(ctx, rawIDToken)
		if err != nil {
			return GoogleIdentity{}, fmt.Errorf("%w: %w", ErrInvalidToken, err)
		}

		if idToken.Issuer != GoogleIssuer || idToken.Subject == "" {
			return GoogleIdentity{}, ErrInvalidToken
		}

		if !hasAllowedAudience(idToken.Audience, allowed) {
			return GoogleIdentity{}, ErrInvalidToken
		}

		var claims struct {
			Email         string `json:"email"`
			EmailVerified bool   `json:"email_verified"`
		}

		if err := idToken.Claims(&claims); err != nil {
			return GoogleIdentity{}, fmt.Errorf("%w: %w", ErrInvalidToken, err)
		}

		if !claims.EmailVerified {
			return GoogleIdentity{}, ErrInvalidToken
		}

		email, err := validateEmail(claims.Email)
		if err != nil {
			return GoogleIdentity{}, ErrInvalidToken
		}

		return GoogleIdentity{
			Issuer:  idToken.Issuer,
			Subject: idToken.Subject,
			Email:   email,
		}, nil
	}
}

func hasAllowedAudience(audiences, allowed []string) bool {
	for _, aud := range audiences {
		if slices.Contains(allowed, aud) {
			return true
		}
	}

	return false
}
