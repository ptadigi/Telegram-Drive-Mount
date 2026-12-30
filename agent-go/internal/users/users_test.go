package users

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"telegram-drive-agent/internal/db"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return New(database)
}

func TestRegisterFirstAdminAndAuthenticateFlow(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()

	has, err := svc.HasAnyUser(ctx)
	if err != nil {
		t.Fatalf("HasAnyUser: %v", err)
	}
	if has {
		t.Fatalf("expected no users initially")
	}

	user, token, expires, err := svc.RegisterFirstAdmin(ctx, "Admin@Example.com", "secret123", "Admin", "test-agent")
	if err != nil {
		t.Fatalf("RegisterFirstAdmin: %v", err)
	}
	if user.ID == "" || user.Email != "admin@example.com" || user.Role != "admin" {
		t.Fatalf("unexpected user: %+v", user)
	}
	if token == "" {
		t.Fatalf("expected session token")
	}
	if !expires.After(time.Now()) {
		t.Fatalf("expected future expiry, got %v", expires)
	}

	has, err = svc.HasAnyUser(ctx)
	if err != nil {
		t.Fatalf("HasAnyUser after register: %v", err)
	}
	if !has {
		t.Fatalf("expected user to exist")
	}

	// Second registration must be rejected.
	_, _, _, err = svc.RegisterFirstAdmin(ctx, "other@example.com", "secret123", "Other", "ua")
	if err == nil {
		t.Fatalf("expected error when registering second admin via RegisterFirstAdmin")
	}

	// Authenticate happy path.
	authed, err := svc.Authenticate(ctx, "admin@example.com", "secret123")
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if authed.ID != user.ID || authed.Email != user.Email {
		t.Fatalf("Authenticate returned wrong user: %+v", authed)
	}

	// Wrong password / unknown email.
	if _, err := svc.Authenticate(ctx, "admin@example.com", "wrongpass"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for wrong password, got %v", err)
	}
	if _, err := svc.Authenticate(ctx, "nobody@example.com", "secret123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for unknown email, got %v", err)
	}
}

func TestSessionResolveInvalidAndExpiredTokens(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()

	user, _, _, err := svc.RegisterFirstAdmin(ctx, "a@example.com", "secret123", "A", "ua")
	if err != nil {
		t.Fatalf("RegisterFirstAdmin: %v", err)
	}

	// Invalid / empty token.
	if _, err := svc.ResolveSession(ctx, ""); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected ErrSessionInvalid for empty token, got %v", err)
	}
	if _, err := svc.ResolveSession(ctx, "not-a-real-token"); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected ErrSessionInvalid for random token, got %v", err)
	}

	// Valid session resolves.
	token, expires, err := svc.CreateSession(ctx, user.ID, "ua")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if !expires.After(time.Now()) {
		t.Fatalf("expected future expiry")
	}
	resolved, err := svc.ResolveSession(ctx, token)
	if err != nil {
		t.Fatalf("ResolveSession valid token: %v", err)
	}
	if resolved.ID != user.ID || resolved.Email != user.Email {
		t.Fatalf("resolved wrong user: %+v", resolved)
	}

	// Expired token is rejected.
	expiredToken, err := newToken()
	if err != nil {
		t.Fatalf("newToken: %v", err)
	}
	past := time.Now().Add(-1 * time.Hour).Unix()
	if _, err := svc.db.ExecContext(ctx, `INSERT INTO user_sessions (token, user_id, created_at, expires_at, user_agent) VALUES (?, ?, ?, ?, ?)`, hashSessionToken(expiredToken), user.ID, past, past, "ua"); err != nil {
		t.Fatalf("insert expired session: %v", err)
	}
	if _, err := svc.ResolveSession(ctx, expiredToken); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected ErrSessionInvalid for expired token, got %v", err)
	}

	// Deleted session is rejected.
	if err := svc.DeleteSession(ctx, token); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := svc.ResolveSession(ctx, token); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected ErrSessionInvalid after delete, got %v", err)
	}
	// Deleting empty/unknown token is a no-op.
	if err := svc.DeleteSession(ctx, ""); err != nil {
		t.Fatalf("DeleteSession empty: %v", err)
	}
	if err := svc.DeleteSession(ctx, "missing"); err != nil {
		t.Fatalf("DeleteSession missing: %v", err)
	}
}

func TestUserIsolationSessionsAndAuth(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()

	admin, _, _, err := svc.RegisterFirstAdmin(ctx, "admin@example.com", "admin-pass", "Admin", "ua")
	if err != nil {
		t.Fatalf("RegisterFirstAdmin: %v", err)
	}
	userB, err := svc.Create(ctx, "b@example.com", "password-b", "User B", "user")
	if err != nil {
		t.Fatalf("Create user B: %v", err)
	}
	if userB.ID == admin.ID {
		t.Fatalf("users must have distinct IDs")
	}

	count, err := svc.CountUsers(ctx)
	if err != nil {
		t.Fatalf("CountUsers: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected 2 users, got %d", count)
	}

	// Each user authenticates only with their own credentials.
	authedA, err := svc.Authenticate(ctx, "admin@example.com", "admin-pass")
	if err != nil {
		t.Fatalf("Authenticate A: %v", err)
	}
	if authedA.ID != admin.ID {
		t.Fatalf("Authenticate A returned wrong user: %+v", authedA)
	}
	if _, err := svc.Authenticate(ctx, "admin@example.com", "password-b"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("admin password must not authenticate as B's password, got %v", err)
	}
	authedB, err := svc.Authenticate(ctx, "b@example.com", "password-b")
	if err != nil {
		t.Fatalf("Authenticate B: %v", err)
	}
	if authedB.ID != userB.ID {
		t.Fatalf("Authenticate B returned wrong user: %+v", authedB)
	}

	// Sessions are isolated per user.
	tokenA, _, err := svc.CreateSession(ctx, admin.ID, "ua-a")
	if err != nil {
		t.Fatalf("CreateSession A: %v", err)
	}
	tokenB, _, err := svc.CreateSession(ctx, userB.ID, "ua-b")
	if err != nil {
		t.Fatalf("CreateSession B: %v", err)
	}
	if tokenA == tokenB {
		t.Fatalf("session tokens must be distinct")
	}

	resolvedA, err := svc.ResolveSession(ctx, tokenA)
	if err != nil {
		t.Fatalf("ResolveSession A: %v", err)
	}
	resolvedB, err := svc.ResolveSession(ctx, tokenB)
	if err != nil {
		t.Fatalf("ResolveSession B: %v", err)
	}
	if resolvedA.ID != admin.ID || resolvedA.Email != admin.Email {
		t.Fatalf("token A resolved to wrong user: %+v", resolvedA)
	}
	if resolvedB.ID != userB.ID || resolvedB.Email != userB.Email {
		t.Fatalf("token B resolved to wrong user: %+v", resolvedB)
	}
	if resolvedA.ID == resolvedB.ID {
		t.Fatalf("user isolation violated: both tokens resolved to same user %s", resolvedA.ID)
	}

	// Deleting A's session must not affect B.
	if err := svc.DeleteSession(ctx, tokenA); err != nil {
		t.Fatalf("DeleteSession A: %v", err)
	}
	if _, err := svc.ResolveSession(ctx, tokenA); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("A session should be invalid after delete, got %v", err)
	}
	stillB, err := svc.ResolveSession(ctx, tokenB)
	if err != nil {
		t.Fatalf("B session should remain valid after deleting A: %v", err)
	}
	if stillB.ID != userB.ID {
		t.Fatalf("B session resolved to wrong user after A delete: %+v", stillB)
	}
}

func TestTokenHelpersAndCookieRoundTrip(t *testing.T) {
	// hashSessionToken is deterministic and does not return the raw token.
	raw := "example-token"
	h1 := hashSessionToken(raw)
	h2 := hashSessionToken(raw)
	if h1 != h2 || h1 == "" || h1 == raw {
		t.Fatalf("unexpected hash behavior: %q %q", h1, h2)
	}
	if hashSessionToken("different") == h1 {
		t.Fatalf("different tokens must hash differently")
	}

	// TokenFromRequest prefers cookie, then bearer.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if got := TokenFromRequest(r); got != "" {
		t.Fatalf("expected empty token, got %q", got)
	}
	r.Header.Set("Authorization", "Bearer bearer-token")
	if got := TokenFromRequest(r); got != "bearer-token" {
		t.Fatalf("expected bearer token, got %q", got)
	}
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: "cookie-token"})
	if got := TokenFromRequest(r); got != "cookie-token" {
		t.Fatalf("expected cookie token to win, got %q", got)
	}

	// Cookie write/clear round trip.
	w := httptest.NewRecorder()
	expires := time.Now().Add(time.Hour)
	req := httptest.NewRequest(http.MethodPost, "http://example.com/login", nil)
	WriteSessionCookie(w, req, "abc123", expires)
	res := w.Result()
	cookies := res.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 cookie, got %d", len(cookies))
	}
	c := cookies[0]
	if c.Name != sessionCookie || c.Value != "abc123" || !c.HttpOnly || c.Path != "/" {
		t.Fatalf("unexpected cookie: %+v", c)
	}
	if c.Secure {
		t.Fatalf("http request should not set Secure")
	}

	w2 := httptest.NewRecorder()
	secureReq := httptest.NewRequest(http.MethodPost, "https://example.com/login", nil)
	WriteSessionCookie(w2, secureReq, "abc123", expires)
	if !w2.Result().Cookies()[0].Secure {
		t.Fatalf("https request should set Secure cookie")
	}

	w3 := httptest.NewRecorder()
	ClearSessionCookie(w3, req)
	cleared := w3.Result().Cookies()[0]
	if cleared.MaxAge != -1 || cleared.Value != "" {
		t.Fatalf("expected cleared cookie, got %+v", cleared)
	}
}
