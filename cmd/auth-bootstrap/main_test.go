package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thetherian/internal/auth"
	"thetherian/internal/db"
)

func TestBootstrapCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.db")
	database, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	migration, err := os.ReadFile("../../migrations/017_auth.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(string(migration)); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("go", "run", ".", "-db", path)
	command.Env = append(os.Environ(), "BROWSER_ORIGIN=https://admin.example")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("bootstrap command: %v: %s", err, output)
	}
	manager, err := auth.New(database, "https://admin.example")
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Setup(context.Background(), strings.TrimSpace(string(output)), "admin", "a sufficiently long password"); err != nil {
		t.Fatalf("setup using issued token: %v", err)
	}
	command = exec.Command("go", "run", ".", "-db", path, "-origin", "https://admin.example")
	if output, err := command.CombinedOutput(); err == nil || !strings.Contains(string(output), "administrator already configured") {
		t.Fatalf("issuing token after setup: %v: %s", err, output)
	}
}

func TestRecoveryCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.db")
	database, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	migration, err := os.ReadFile("../../migrations/017_auth.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(string(migration)); err != nil {
		t.Fatal(err)
	}
	manager, err := auth.New(database, "https://admin.example")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	oldToken, err := manager.IssueBootstrapToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Setup(ctx, oldToken, "admin", "a sufficiently long password"); err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(oldToken)
	if err != nil {
		t.Fatal(err)
	}
	oldHash := sha256.Sum256(decoded)
	if _, err := database.Exec(`INSERT INTO auth_bootstrap (id, token_hash, expires_at) VALUES (1, ?, ?)`, oldHash[:], time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	login := httptest.NewRequest(http.MethodPost, "https://admin.example/login", nil)
	login.Header.Set("Origin", "https://admin.example")
	response := httptest.NewRecorder()
	if err := manager.Login(response, login, "admin", "a sufficiently long password"); err != nil {
		t.Fatal(err)
	}
	oldSession := response.Result().Cookies()[0]
	if _, err := database.Exec(`INSERT INTO auth_rate_limits (action, window_start, attempts) VALUES ('setup', ?, 5), ('login', ?, 10) ON CONFLICT(action) DO UPDATE SET window_start = excluded.window_start, attempts = excluded.attempts`, time.Now().Unix(), time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("go", "run", ".", "-db", path, "-origin", "https://admin.example", "-recover")
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("recovery command: %v: %s", err, stderr.String())
	}
	token := strings.TrimSpace(stdout.String())
	if token == "" || token == oldToken || strings.Contains(stderr.String(), token) {
		t.Fatal("recovery token missing, reused, or exposed on stderr")
	}
	var stored []byte
	var expires int64
	if err := database.QueryRow(`SELECT token_hash, expires_at FROM auth_bootstrap`).Scan(&stored, &expires); err != nil {
		t.Fatal(err)
	}
	if len(stored) != 32 || string(stored) == token || expires <= time.Now().Unix() || expires > time.Now().Add(15*time.Minute).Unix() {
		t.Fatal("recovery token is not hashed or has an invalid expiry")
	}
	request := httptest.NewRequest(http.MethodGet, "https://admin.example/protected", nil)
	request.AddCookie(oldSession)
	if _, err := manager.CSRFToken(request); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("old session: %v", err)
	}
	if err := manager.Setup(ctx, oldToken, "admin", "a sufficiently long password"); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("old token: %v", err)
	}
	if err := manager.Setup(ctx, token, "replacement", "another sufficiently long password"); err != nil {
		t.Fatalf("setup using recovery token: %v", err)
	}
	if err := manager.Setup(ctx, token, "replacement", "another sufficiently long password"); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("reused recovery token: %v", err)
	}
	if err := manager.Login(httptest.NewRecorder(), login, "admin", "a sufficiently long password"); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("old credentials: %v", err)
	}
	if err := manager.Login(httptest.NewRecorder(), login, "replacement", "another sufficiently long password"); err != nil {
		t.Fatalf("new credentials: %v", err)
	}
}
