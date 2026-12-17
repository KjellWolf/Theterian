// Package auth provides local administrator authentication backed by SQLite.
// BrowserHandler provides opt-in browser routes and protection. Callers must
// serve browser traffic over HTTPS and restrict database and listener access.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	CookieName          = "__Host-thetherian-session"
	CSRFHeader          = "X-CSRF-Token"
	bootstrapTTL        = 15 * time.Minute
	sessionTTL          = 12 * time.Hour
	passwordMemory      = 64 * 1024
	passwordIterations  = 3
	passwordParallelism = 1
)

var (
	ErrUnauthorized = errors.New("invalid credentials or session")
	ErrForbidden    = errors.New("origin or CSRF validation failed")
	ErrRateLimited  = errors.New("authentication rate limit exceeded")
	ErrAlreadySetup = errors.New("administrator already configured")
	ErrNotSetup     = errors.New("administrator not configured")
	ErrInvalidInput = errors.New("invalid input")
	passwordSlots   = make(chan struct{}, 2)
)

// Auth holds the database and allowed browser origins. It is safe for concurrent use.
type Auth struct {
	db      *sql.DB
	origins map[string]struct{}
}

// New requires an HTTPS origin without path, credentials, query, or fragment.
func New(database *sql.DB, origin string) (*Auth, error) {
	return NewWithOrigins(database, []string{origin})
}

func NewWithOrigins(database *sql.DB, origins []string) (*Auth, error) {
	if database == nil || len(origins) == 0 {
		return nil, ErrInvalidInput
	}
	allowed := make(map[string]struct{}, len(origins))
	for _, origin := range origins {
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.Hostname() == "" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.ForceQuery || parsed.Opaque != "" || parsed.String() != origin {
			return nil, ErrInvalidInput
		}
		allowed[origin] = struct{}{}
	}
	return &Auth{db: database, origins: allowed}, nil
}

func randomToken() (string, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

func tokenHash(token string) ([]byte, bool) {
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(decoded) != 32 || base64.RawURLEncoding.EncodeToString(decoded) != token {
		return nil, false
	}
	hash := sha256.Sum256(decoded)
	return hash[:], true
}

// It is intended for a trusted local CLI, never an unauthenticated HTTP endpoint.
// Deliver the returned secret securely and never log it. Issuing another token
// invalidates the previous one; issuing one after setup returns ErrAlreadySetup.
func (auth *Auth) IssueBootstrapToken(ctx context.Context) (string, error) {
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	hash, _ := tokenHash(token)
	result, err := auth.db.ExecContext(ctx, `INSERT INTO auth_bootstrap (id, token_hash, expires_at)
		SELECT 1, ?, ? WHERE NOT EXISTS (SELECT 1 FROM auth_admin)
		ON CONFLICT(id) DO UPDATE SET token_hash = excluded.token_hash, expires_at = excluded.expires_at
		WHERE NOT EXISTS (SELECT 1 FROM auth_admin)`, hash, time.Now().Add(bootstrapTTL).Unix())
	if err != nil {
		return "", err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if rows != 1 {
		return "", ErrAlreadySetup
	}
	return token, nil
}

// RecoverAdministrator revokes the existing administrator and all sessions,
// resets authentication rate limits, and issues a single-use setup token.
// Only trusted local code with database access should invoke this operation.
// The token is valid for 15 minutes and must be delivered securely, not logged.
func (auth *Auth) RecoverAdministrator(ctx context.Context) (string, error) {
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	hash, _ := tokenHash(token)
	tx, err := auth.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `DELETE FROM auth_admin WHERE id = 1`)
	if err != nil {
		return "", err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if rows != 1 {
		return "", ErrNotSetup
	}
	for _, statement := range []string{
		`DELETE FROM auth_sessions`,
		`DELETE FROM auth_bootstrap`,
		`DELETE FROM auth_rate_limits`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return "", err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO auth_bootstrap (id, token_hash, expires_at) VALUES (1, ?, ?)`, hash, time.Now().Add(bootstrapTTL).Unix()); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return token, nil
}

// Setup consumes a valid bootstrap token and creates the only administrator.
// Usernames are 1-128 bytes with no surrounding whitespace; passwords must be
// 12-1024 bytes. If exposed over HTTP, require ValidateOrigin and HTTPS first.
func (auth *Auth) Setup(ctx context.Context, token, username, password string) error {
	if err := auth.limit(ctx, "setup", 5); err != nil {
		return err
	}
	if username == "" || len(username) > 128 || strings.TrimSpace(username) != username || len(password) < 12 || len(password) > 1024 {
		return ErrInvalidInput
	}
	hash, valid := tokenHash(token)
	if !valid {
		return ErrUnauthorized
	}
	var exists int
	err := auth.db.QueryRowContext(ctx, `SELECT 1 FROM auth_bootstrap WHERE id = 1 AND token_hash = ? AND expires_at > ? AND NOT EXISTS (SELECT 1 FROM auth_admin)`, hash, time.Now().Unix()).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}
	passwordHash, err := hashPassword(password)
	if err != nil {
		return err
	}
	tx, err := auth.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO auth_admin (id, username, password_hash, created_at)
		SELECT 1, ?, ?, ? FROM auth_bootstrap WHERE id = 1 AND token_hash = ? AND expires_at > ?
		AND NOT EXISTS (SELECT 1 FROM auth_admin)`, username, passwordHash, time.Now().Unix(), hash, time.Now().Unix())
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return ErrUnauthorized
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM auth_bootstrap`); err != nil {
		return err
	}
	return tx.Commit()
}

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	passwordSlots <- struct{}{}
	defer func() { <-passwordSlots }()
	key := argon2.IDKey([]byte(password), salt, passwordIterations, passwordMemory, passwordParallelism, 32)
	return fmt.Sprintf("$argon2id$v=19$m=65536,t=3,p=1$%s$%s", base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

func verifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != "v=19" || parts[3] != "m=65536,t=3,p=1" {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) != 16 {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) != 32 {
		return false
	}
	passwordSlots <- struct{}{}
	defer func() { <-passwordSlots }()
	got := argon2.IDKey([]byte(password), salt, passwordIterations, passwordMemory, passwordParallelism, 32)
	return subtle.ConstantTimeCompare(got, want) == 1
}

// limit is an atomic, database-backed fixed window shared by all clients and
// processes. Attempts, including successful ones, count towards the limit.
func (auth *Auth) limit(ctx context.Context, action string, maximum int) error {
	now := time.Now().Unix()
	var attempts int
	err := auth.db.QueryRowContext(ctx, `INSERT INTO auth_rate_limits (action, window_start, attempts) VALUES (?, ?, 1)
		ON CONFLICT(action) DO UPDATE SET
		window_start = CASE WHEN auth_rate_limits.window_start <= ? THEN excluded.window_start ELSE auth_rate_limits.window_start END,
		attempts = CASE WHEN auth_rate_limits.window_start <= ? THEN 1 ELSE auth_rate_limits.attempts + 1 END
		WHERE auth_rate_limits.window_start <= ? OR auth_rate_limits.attempts < ? RETURNING attempts`, action, now, now-60, now-60, now-60, maximum).Scan(&attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRateLimited
	}
	return err
}

// ValidateOrigin requires exactly one allowed HTTPS Origin matching request.Host,
// including its port. Use it for unauthenticated state-changing handlers such as setup.
func (auth *Auth) ValidateOrigin(request *http.Request) error {
	origins := request.Header.Values("Origin")
	if len(origins) != 1 || origins[0] != "https://"+request.Host {
		return ErrForbidden
	}
	if _, ok := auth.origins[origins[0]]; !ok {
		return ErrForbidden
	}
	return nil
}

// Login validates Origin and credentials, counts the attempt, and sets a
// Secure, HttpOnly, SameSite=Strict session cookie. The caller must enforce
// POST and limit request-body size before calling it. It rotates any old session.
func (auth *Auth) Login(response http.ResponseWriter, request *http.Request, username, password string) error {
	if request.Method != http.MethodPost {
		return ErrForbidden
	}
	if err := auth.ValidateOrigin(request); err != nil {
		return err
	}
	if err := auth.limit(request.Context(), "login", 10); err != nil {
		return err
	}
	if len(username) > 128 || len(password) > 1024 {
		return ErrUnauthorized
	}
	var storedUsername, encoded string
	err := auth.db.QueryRowContext(request.Context(), `SELECT username, password_hash FROM auth_admin WHERE id = 1`).Scan(&storedUsername, &encoded)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if errors.Is(err, sql.ErrNoRows) {
		encoded = "$argon2id$v=19$m=65536,t=3,p=1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	}
	valid := verifyPassword(password, encoded)
	if !valid || storedUsername != username || err != nil {
		return ErrUnauthorized
	}
	token, err := randomToken()
	if err != nil {
		return err
	}
	hash, _ := tokenHash(token)
	now := time.Now()
	if err := auth.createSession(request, hash, now, storedUsername, encoded); err != nil {
		return err
	}
	http.SetCookie(response, &http.Cookie{Name: CookieName, Value: token, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: int(sessionTTL.Seconds()), Expires: now.Add(sessionTTL)})
	response.Header().Set("Cache-Control", "no-store")
	return nil
}

func (auth *Auth) createSession(request *http.Request, hash []byte, now time.Time, username, passwordHash string) error {
	tx, err := auth.db.BeginTx(request.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(request.Context(), `DELETE FROM auth_sessions WHERE expires_at <= ?`, now.Unix()); err != nil {
		return err
	}
	if oldHash, ok := sessionHash(request); ok {
		if _, err = tx.ExecContext(request.Context(), `DELETE FROM auth_sessions WHERE token_hash = ?`, oldHash); err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(request.Context(), `INSERT INTO auth_sessions (token_hash, expires_at, created_at)
		SELECT ?, ?, ? WHERE EXISTS (SELECT 1 FROM auth_admin WHERE id = 1 AND username = ? AND password_hash = ?)`, hash, now.Add(sessionTTL).Unix(), now.Unix(), username, passwordHash)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return ErrUnauthorized
	}
	return tx.Commit()
}

func sessionHash(request *http.Request) ([]byte, bool) {
	cookies := request.CookiesNamed(CookieName)
	if len(cookies) != 1 {
		return nil, false
	}
	return tokenHash(cookies[0].Value)
}

func (auth *Auth) authenticated(request *http.Request) error {
	hash, ok := sessionHash(request)
	if !ok {
		return ErrUnauthorized
	}
	var exists int
	err := auth.db.QueryRowContext(request.Context(), `SELECT 1 FROM auth_sessions WHERE token_hash = ? AND expires_at > ?`, hash, time.Now().Unix()).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUnauthorized
	}
	return err
}

// CSRFToken returns a session-bound token for an authenticated request. Expose
// it only to same-origin clients in a no-store response, never in URLs or logs.
func (auth *Auth) CSRFToken(request *http.Request) (string, error) {
	if err := auth.authenticated(request); err != nil {
		return "", err
	}
	cookie, _ := request.Cookie(CookieName)
	mac := hmac.New(sha256.New, []byte(cookie.Value))
	mac.Write([]byte("thetherian-csrf-v1"))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (auth *Auth) authorize(request *http.Request) error {
	if err := auth.authenticated(request); err != nil {
		return err
	}
	switch request.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return nil
	default:
		if err := auth.ValidateOrigin(request); err != nil {
			return err
		}
		expected, err := auth.CSRFToken(request)
		if err != nil {
			return err
		}
		values := request.Header.Values(CSRFHeader)
		if len(values) != 1 || !hmac.Equal([]byte(values[0]), []byte(expected)) {
			return ErrForbidden
		}
		return nil
	}
}

// Protect requires a valid session and, for methods other than GET, HEAD and
// OPTIONS, the configured Origin and the session's X-CSRF-Token header. Safe
// methods must not mutate state. Database failures fail closed with HTTP 500.
func (auth *Auth) Protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Cache-Control", "no-store")
		if err := auth.authorize(request); err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, ErrUnauthorized) {
				status = http.StatusUnauthorized
			}
			if errors.Is(err, ErrForbidden) {
				status = http.StatusForbidden
			}
			http.Error(response, http.StatusText(status), status)
			return
		}
		next.ServeHTTP(response, request)
	})
}

// Logout requires POST, a valid session, Origin and CSRF token. It revokes the
// session in the database before deleting the browser cookie.
func (auth *Auth) Logout(response http.ResponseWriter, request *http.Request) error {
	if request.Method != http.MethodPost {
		return ErrForbidden
	}
	if err := auth.authorize(request); err != nil {
		return err
	}
	hash, _ := sessionHash(request)
	if _, err := auth.db.ExecContext(request.Context(), `DELETE FROM auth_sessions WHERE token_hash = ?`, hash); err != nil {
		return err
	}
	http.SetCookie(response, &http.Cookie{Name: CookieName, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1, Expires: time.Unix(1, 0)})
	response.Header().Set("Cache-Control", "no-store")
	return nil
}

// ChangePassword updates the administrator password and revokes every other session.
// The caller must provide a request authorized with the current session's CSRF token.
func (auth *Auth) ChangePassword(request *http.Request, currentPassword, newPassword string) error {
	if request.Method != http.MethodPost {
		return ErrForbidden
	}
	if err := auth.authorize(request); err != nil {
		return err
	}
	if len(newPassword) < 12 || len(newPassword) > 1024 {
		return ErrInvalidInput
	}
	var stored string
	if err := auth.db.QueryRowContext(request.Context(), `SELECT password_hash FROM auth_admin WHERE id = 1`).Scan(&stored); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUnauthorized
		}
		return err
	}
	if !verifyPassword(currentPassword, stored) {
		return ErrUnauthorized
	}
	passwordHash, err := hashPassword(newPassword)
	if err != nil {
		return err
	}
	session, ok := sessionHash(request)
	if !ok {
		return ErrUnauthorized
	}
	tx, err := auth.db.BeginTx(request.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(request.Context(), `UPDATE auth_admin SET password_hash = ? WHERE id = 1`, passwordHash); err != nil {
		return err
	}
	if _, err := tx.ExecContext(request.Context(), `DELETE FROM auth_sessions WHERE token_hash != ?`, session); err != nil {
		return err
	}
	return tx.Commit()
}
