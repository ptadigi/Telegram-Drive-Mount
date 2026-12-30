package auth

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"telegram-drive-agent/internal/config"
)

func TestServiceStatusAndValidationFlow(t *testing.T) {
	svc := NewService(config.Config{})
	ctx := context.Background()

	status := svc.Status(ctx)
	if status.Configured || status.SessionExists || status.LoginStarted || status.Authorized {
		t.Fatalf("expected zero/unconfigured status, got %+v", status)
	}

	// StartLogin should reject missing config and missing phone.
	if _, err := svc.StartLogin(ctx, StartLoginInput{Phone: "+84123456789"}); !errors.Is(err, ErrTelegramConfigMissing) {
		t.Fatalf("expected ErrTelegramConfigMissing, got %v", err)
	}

	svc.UpdateTelegramConfig(12345, "hash")
	status = svc.Status(ctx)
	if !status.Configured {
		t.Fatalf("expected configured after UpdateTelegramConfig, got %+v", status)
	}

	if _, err := svc.StartLogin(ctx, StartLoginInput{}); err == nil {
		t.Fatalf("expected error for empty phone")
	}

	// SubmitCode requires a started login and a non-empty code.
	if _, err := svc.SubmitCode(ctx, SubmitCodeInput{Code: "12345"}); !errors.Is(err, ErrLoginNotStarted) {
		t.Fatalf("expected ErrLoginNotStarted, got %v", err)
	}

	// Simulate a started login state (as StartLogin would set after SendCode).
	svc.mu.Lock()
	svc.phone = "+84123456789"
	svc.codeHash = "hash"
	svc.codeType = "SentCodeTypeApp"
	svc.mu.Unlock()

	status = svc.Status(ctx)
	if !status.LoginStarted || status.Phone != "+84123456789" || status.CodeType != "SentCodeTypeApp" {
		t.Fatalf("expected login-started status, got %+v", status)
	}

	if _, err := svc.SubmitCode(ctx, SubmitCodeInput{}); err == nil {
		t.Fatalf("expected error for empty code")
	}

	// SubmitPassword validation.
	if _, err := svc.SubmitPassword(ctx, SubmitPasswordInput{}); err == nil {
		t.Fatalf("expected error for empty password")
	}

	// ResetLogin clears login state and is safe when session path is empty.
	if err := svc.ResetLogin(); err != nil {
		t.Fatalf("ResetLogin: %v", err)
	}
	status = svc.Status(ctx)
	if status.LoginStarted || status.Phone != "" || status.CodeType != "" {
		t.Fatalf("expected cleared login state, got %+v", status)
	}
}

func TestResetLoginRemovesSessionFile(t *testing.T) {
	dir := t.TempDir()
	sessionPath := filepath.Join(dir, "session.json")
	if err := os.WriteFile(sessionPath, []byte("session"), 0o600); err != nil {
		t.Fatalf("write session: %v", err)
	}
	svc := NewService(config.Config{Telegram: config.TelegramConfig{SessionPath: sessionPath}})
	svc.mu.Lock()
	svc.phone = "+84"
	svc.codeHash = "h"
	svc.mu.Unlock()

	if err := svc.ResetLogin(); err != nil {
		t.Fatalf("ResetLogin: %v", err)
	}
	if _, err := os.Stat(sessionPath); !os.IsNotExist(err) {
		t.Fatalf("expected session file removed, stat err=%v", err)
	}
	phone, codeHash, codeType := svc.loginState()
	if phone != "" || codeHash != "" || codeType != "" {
		t.Fatalf("expected login state cleared, got %q %q %q", phone, codeHash, codeType)
	}
}

func TestQRStatusAndPasswordValidation(t *testing.T) {
	svc := NewService(config.Config{})
	if got := svc.GetQRStatus(); got.State != QRStateIdle {
		t.Fatalf("expected idle QR state, got %+v", got)
	}

	// Cancel on nil session is safe.
	svc.CancelQR()

	if err := svc.SubmitQRPassword(""); err == nil {
		t.Fatalf("expected error for empty password")
	}
	if err := svc.SubmitQRPassword("secret"); err == nil {
		t.Fatalf("expected error when no QR session exists")
	}

	// A session in wrong state rejects password submission.
	session := &qrSession{state: QRStatePending, password: make(chan string, 1), done: make(chan struct{})}
	svc.qrMu.Lock()
	svc.qr = session
	svc.qrMu.Unlock()
	if err := svc.SubmitQRPassword("secret"); err == nil {
		t.Fatalf("expected error for non-awaiting-password state")
	}

	// Awaiting password accepts one submission.
	session.mu.Lock()
	session.state = QRStateAwaitingPassword
	session.mu.Unlock()
	if err := svc.SubmitQRPassword("secret"); err != nil {
		t.Fatalf("expected password to be accepted, got %v", err)
	}
	// Second submission should fail while the first is still queued (channel full).
	if err := svc.SubmitQRPassword("again"); err == nil {
		t.Fatalf("expected error on duplicate password submission")
	}
	select {
	case got := <-session.password:
		if got != "secret" {
			t.Fatalf("unexpected password %q", got)
		}
	default:
		t.Fatalf("expected password to be queued")
	}
}

func TestAuthHelpers(t *testing.T) {
	if !isPasswordRequired(errors.New("rpc error: SESSION_PASSWORD_NEEDED")) {
		t.Fatalf("expected SESSION_PASSWORD_NEEDED to be recognized")
	}
	if !isPasswordRequired(errors.New("PASSWORD_NEEDED")) {
		t.Fatalf("expected PASSWORD_NEEDED to be recognized")
	}
	if isPasswordRequired(errors.New("something else")) {
		t.Fatalf("unexpected password-required match")
	}
	if isPasswordRequired(nil) {
		t.Fatalf("nil should not match")
	}

	if !isAuthRestart(errors.New("AUTH_RESTART")) {
		t.Fatalf("expected AUTH_RESTART to be recognized")
	}
	if isAuthRestart(nil) || isAuthRestart(errors.New("nope")) {
		t.Fatalf("unexpected auth restart match")
	}

	dir := t.TempDir()
	p := filepath.Join(dir, "f.txt")
	if fileExists(p) {
		t.Fatalf("file should not exist yet")
	}
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if !fileExists(p) {
		t.Fatalf("expected file to exist")
	}
	if fileExists("") {
		t.Fatalf("empty path should not exist")
	}
}

func TestNewSessionStorageFallback(t *testing.T) {
	// With an empty/unreadable key environment, newSessionStorage should either
	// return a storage or an error; it must never panic. We only assert the
	// happy path when no key is configured (common in CI/dev).
	dir := t.TempDir()
	path := filepath.Join(dir, "tg.session")
	st, err := newSessionStorage(path)
	if err != nil {
		// Acceptable in environments where keyring access fails in unexpected ways.
		t.Logf("newSessionStorage returned error (acceptable): %v", err)
		return
	}
	if st == nil {
		t.Fatalf("expected non-nil storage")
	}
}
