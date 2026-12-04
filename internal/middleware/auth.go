// File: internal/middleware/auth.go
package middleware

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/stranger86952/hermes-backend/internal/model"
)

const (
	SessionCookieName    = "hermes_session"
	defaultLocalSecret   = "hermes-local-dev-jwt-secret-change-in-production"
	defaultTokenTTLHours = 24 * 7
)

type contextKey string

const (
	contextKeyUserID   contextKey = "hermes_user_id"
	contextKeyUserRole contextKey = "hermes_user_role"
)

type SessionClaims struct {
	Role string `json:"role"`
	jwt.RegisteredClaims
}

type AuthMiddleware struct {
	jwtSecret    []byte
	cookieSecure bool
	tokenTTL     time.Duration
}

func isProductionEnv() bool {
	if os.Getenv("K_SERVICE") != "" {
		return true
	}
	for _, key := range []string{"APP_ENV", "ENV", "GO_ENV"} {
		if strings.EqualFold(strings.TrimSpace(os.Getenv(key)), "production") {
			return true
		}
	}
	return false
}

func NewAuthMiddlewareFromEnv() (*AuthMiddleware, error) {
	prod := isProductionEnv()

	secret := strings.TrimSpace(os.Getenv("JWT_SECRET"))
	if secret == "" {
		if prod {
			return nil, errors.New("JWT_SECRET must be set in production environment")
		}
		log.Printf("WARNING: JWT_SECRET is not set; using fallback secret for local development only")
		secret = defaultLocalSecret
	}

	cookieSecure := prod
	if rawSecure := strings.TrimSpace(os.Getenv("COOKIE_SECURE")); rawSecure != "" {
		parsed, err := strconv.ParseBool(rawSecure)
		if err != nil {
			return nil, fmt.Errorf("invalid COOKIE_SECURE value %q: %w", rawSecure, err)
		}
		cookieSecure = parsed
	}

	ttlHours := defaultTokenTTLHours
	if rawHours := strings.TrimSpace(os.Getenv("JWT_EXPIRES_HOURS")); rawHours != "" {
		parsed, err := strconv.Atoi(rawHours)
		if err != nil || parsed <= 0 {
			return nil, fmt.Errorf("invalid JWT_EXPIRES_HOURS value %q", rawHours)
		}
		ttlHours = parsed
	}

	return &AuthMiddleware{
		jwtSecret:    []byte(secret),
		cookieSecure: cookieSecure,
		tokenTTL:     time.Duration(ttlHours) * time.Hour,
	}, nil
}

func (m *AuthMiddleware) IssueSessionCookie(w http.ResponseWriter, userID, role string) error {
	now := time.Now().UTC()
	claims := SessionClaims{
		Role: role,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(m.tokenTTL)),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(m.jwtSecret)
	if err != nil {
		return fmt.Errorf("sign jwt: %w", err)
	}

	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    signed,
		Path:     "/",
		HttpOnly: true,
		Secure:   m.cookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(m.tokenTTL.Seconds()),
	})
	return nil
}

func (m *AuthMiddleware) ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   m.cookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
	})
}

func (m *AuthMiddleware) parseClaimsFromRequest(r *http.Request) (*SessionClaims, bool) {
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return nil, false
	}

	claims := &SessionClaims{}
	token, err := jwt.ParseWithClaims(
		cookie.Value,
		claims,
		func(t *jwt.Token) (any, error) {
			return m.jwtSecret, nil
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithExpirationRequired(),
	)
	if err != nil || !token.Valid || strings.TrimSpace(claims.Subject) == "" {
		return nil, false
	}
	return claims, true
}

func (m *AuthMiddleware) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(SessionCookieName)
		if err != nil || strings.TrimSpace(cookie.Value) == "" {
			WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
			return
		}

		claims, ok := m.parseClaimsFromRequest(r)
		if !ok {
			WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "セッションが無効または期限切れです。", nil)
			return
		}

		ctx := context.WithValue(r.Context(), contextKeyUserID, claims.Subject)
		ctx = context.WithValue(ctx, contextKeyUserRole, claims.Role)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// OptionalAuth は有効なセッション Cookie がある場合のみ userID を context に格納し、未認証でも通過させる。
func (m *AuthMiddleware) OptionalAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if claims, ok := m.parseClaimsFromRequest(r); ok {
			ctx := context.WithValue(r.Context(), contextKeyUserID, claims.Subject)
			ctx = context.WithValue(ctx, contextKeyUserRole, claims.Role)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func UserIDFromContext(ctx context.Context) (string, bool) {
	v, ok := ctx.Value(contextKeyUserID).(string)
	if !ok || strings.TrimSpace(v) == "" {
		return "", false
	}
	return v, true
}

func UserRoleFromContext(ctx context.Context) (string, bool) {
	v, ok := ctx.Value(contextKeyUserRole).(string)
	if !ok || strings.TrimSpace(v) == "" {
		return "", false
	}
	return v, true
}