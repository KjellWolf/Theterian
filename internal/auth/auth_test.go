package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
	"thetherian/internal/db"
	"thetherian/internal/testdb"
)

const testOrigin = "https://admin.example"
const testPassword = "a sufficiently long password"

func testAuth(t *testing.T) (*Auth, *sql.DB) {
	t.Helper()
	if os.Getenv("TEST_POSTGRES") != "" {
		database := testdb.Open(t, "", "../../migrations")
		manager, err := New(database, testOrigin)
		if err != nil {
			t.Fatal(err)
		}
		return manager, database
	}
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	database.SetMaxOpenConns(1)
	t.Cleanup(func() { database.Close() })
	migration, err := os.ReadFile("../../migrations/017_auth.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(string(migration)); err != nil {
		t.Fatal(err)
	}
	auth, err := New(database, testOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return auth, database
}

func setupAdmin(t *testing.T, auth *Auth) {
	t.Helper()
	token, err := auth.IssueBootstrapToken(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.Setup(context.Background(), token, "admin", testPassword); err != nil {
		t.Fatal(err)
	}
}

func loginAdmin(t *testing.T, auth *Auth) *http.Cookie {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, testOrigin+"/login", nil)
	request.Header.Set("Origin", testOrigin)
	response := httptest.NewRecorder()
	if err := auth.Login(response, request, "admin", testPassword); err != nil {
		t.Fatal(err)
	}
	cookies := response.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("got %d cookies", len(cookies))
	}
	return cookies[0]
}

func requestWithCookie(method string, cookie *http.Cookie) *http.Request {
	request := httptest.NewRequest(method, testOrigin+"/protected", nil)
	if cookie != nil {
		request.AddCookie(cookie)
	}
	return request
}

func TestNewRequiresHTTPSOrigin(t *testing.T) {
	auth, database := testAuth(t)
	if auth == nil {
		t.Fatal("missing auth")
	}
	for _, origin := range []string{"", "http://example.com", "https://user@example.com", "https://example.com/", "https://example.com?a=b", "https://example.com#fragment", "https://", "https://:443"} {
		if _, err := New(database, origin); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("New(%q): %v", origin, err)
		}
	}
	if _, err := New(nil, testOrigin); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
}

func TestNewWithOrigins(t *testing.T) {
	_, database := testAuth(t)
	for _, origins := range [][]string{nil, {}, {testOrigin, "http://other.example"}, {testOrigin, "https://other.example/path"}} {
		if _, err := NewWithOrigins(database, origins); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("NewWithOrigins(%q): %v", origins, err)
		}
	}
	if _, err := NewWithOrigins(nil, []string{testOrigin}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("nil database: %v", err)
	}
	origins := []string{testOrigin, "https://other.example:8443"}
	manager, err := NewWithOrigins(database, origins)
	if err != nil {
		t.Fatal(err)
	}
	origins[1] = "https://attacker.example"
	for _, test := range []struct {
		host, origin string
		allowed      bool
	}{
		{"admin.example", testOrigin, true},
		{"other.example:8443", "https://other.example:8443", true},
		{"admin.example", "https://other.example:8443", false},
		{"other.example", "https://other.example:8443", false},
		{"other.example:8443", "https://other.example", false},
		{"attacker.example", "https://attacker.example", false},
	} {
		request := httptest.NewRequest(http.MethodPost, "https://"+test.host+"/", nil)
		request.Header.Set("Origin", test.origin)
		err := manager.ValidateOrigin(request)
		if (err == nil) != test.allowed {
			t.Errorf("host %q origin %q: %v", test.host, test.origin, err)
		}
	}
	request := httptest.NewRequest(http.MethodPost, testOrigin+"/", nil)
	request.Header.Add("Origin", testOrigin)
	request.Header.Add("Origin", testOrigin)
	if err := manager.ValidateOrigin(request); !errors.Is(err, ErrForbidden) {
		t.Fatalf("duplicate origin: %v", err)
	}
}

func TestBootstrapSingleUseAndExpiry(t *testing.T) {
	auth, database := testAuth(t)
	ctx := context.Background()
	first, err := auth.IssueBootstrapToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := auth.IssueBootstrapToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("tokens must differ")
	}
	if err := auth.Setup(ctx, first, "admin", testPassword); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("old token: %v", err)
	}
	if _, err := database.Exec(`UPDATE auth_bootstrap SET expires_at = ?`, time.Now().Add(-time.Second).Unix()); err != nil {
		t.Fatal(err)
	}
	if err := auth.Setup(ctx, second, "admin", testPassword); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expired token: %v", err)
	}
	third, err := auth.IssueBootstrapToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var stored []byte
	if err := database.QueryRow(`SELECT token_hash FROM auth_bootstrap`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if string(stored) == third || len(stored) != 32 {
		t.Fatal("bootstrap token is not hashed")
	}
	if err := auth.Setup(ctx, third, "admin", testPassword); err != nil {
		t.Fatal(err)
	}
	var passwordHash string
	if err := database.QueryRow(`SELECT password_hash FROM auth_admin`).Scan(&passwordHash); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(passwordHash, "$argon2id$") || strings.Contains(passwordHash, testPassword) || !verifyPassword(testPassword, passwordHash) {
		t.Fatal("invalid password hash")
	}
	if err := auth.Setup(ctx, third, "admin", testPassword); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("reused token: %v", err)
	}
	if _, err := auth.IssueBootstrapToken(ctx); !errors.Is(err, ErrAlreadySetup) {
		t.Fatalf("reissue after setup: %v", err)
	}
	var count int
	if err := database.QueryRow(`SELECT count(*) FROM auth_bootstrap`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("bootstrap not deleted: %d %v", count, err)
	}
}

func TestSessionCSRFAndLogout(t *testing.T) {
	auth, database := testAuth(t)
	setupAdmin(t, auth)
	cookie := loginAdmin(t, auth)
	if cookie.Name != CookieName || !cookie.Secure || !cookie.HttpOnly || cookie.Path != "/" || cookie.SameSite != http.SameSiteStrictMode || cookie.MaxAge <= 0 {
		t.Fatalf("insecure cookie: %+v", cookie)
	}
	var stored []byte
	if err := database.QueryRow(`SELECT token_hash FROM auth_sessions`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if string(stored) == cookie.Value || len(stored) != 32 {
		t.Fatal("session token is not hashed")
	}
	other, err := New(database, testOrigin)
	if err != nil {
		t.Fatal(err)
	}
	get := requestWithCookie(http.MethodGet, cookie)
	csrf, err := other.CSRFToken(get)
	if err != nil {
		t.Fatal(err)
	}
	protected := other.Protect(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) { response.WriteHeader(http.StatusNoContent) }))
	check := func(request *http.Request, want int) {
		t.Helper()
		response := httptest.NewRecorder()
		protected.ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("%s got %d, want %d", request.Method, response.Code, want)
		}
	}
	check(get, http.StatusNoContent)
	check(requestWithCookie(http.MethodGet, nil), http.StatusUnauthorized)
	post := requestWithCookie(http.MethodPost, cookie)
	check(post, http.StatusForbidden)
	post.Header.Set("Origin", "https://attacker.example")
	post.Header.Set(CSRFHeader, csrf)
	check(post, http.StatusForbidden)
	post.Header.Set("Origin", testOrigin)
	post.Header.Set(CSRFHeader, "wrong")
	check(post, http.StatusForbidden)
	post.Header.Set(CSRFHeader, csrf)
	check(post, http.StatusNoContent)
	post.Header.Add("Origin", testOrigin)
	check(post, http.StatusForbidden)
	post.Header.Del("Origin")
	post.Header.Set("Origin", testOrigin)
	response := httptest.NewRecorder()
	if err := other.Logout(response, post); err != nil {
		t.Fatal(err)
	}
	if cookies := response.Result().Cookies(); len(cookies) != 1 || cookies[0].MaxAge >= 0 {
		t.Fatal("logout did not expire cookie")
	}
	check(get, http.StatusUnauthorized)
}

func TestChangePasswordKeepsCurrentSessionAndRevokesOthers(t *testing.T) {
	auth, _ := testAuth(t)
	setupAdmin(t, auth)
	current := loginAdmin(t, auth)
	other := loginAdmin(t, auth)
	request := requestWithCookie(http.MethodPost, current)
	request.Header.Set("Origin", testOrigin)
	csrf, err := auth.CSRFToken(requestWithCookie(http.MethodGet, current))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set(CSRFHeader, csrf)
	if err := auth.ChangePassword(request, testPassword, "a different secure password"); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.CSRFToken(requestWithCookie(http.MethodGet, other)); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("other session remained valid: %v", err)
	}
	if _, err := auth.CSRFToken(requestWithCookie(http.MethodGet, current)); err != nil {
		t.Fatalf("current session revoked: %v", err)
	}
	login := httptest.NewRequest(http.MethodPost, testOrigin+"/login", nil)
	login.Header.Set("Origin", testOrigin)
	if err := auth.Login(httptest.NewRecorder(), login, "admin", testPassword); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("old password accepted: %v", err)
	}
	if err := auth.Login(httptest.NewRecorder(), login, "admin", "a different secure password"); err != nil {
		t.Fatalf("new password rejected: %v", err)
	}
}

func TestLoginRotationExpiryAndOrigin(t *testing.T) {
	auth, database := testAuth(t)
	setupAdmin(t, auth)
	request := httptest.NewRequest(http.MethodPost, testOrigin+"/login", nil)
	request.Header.Set("Origin", "https://attacker.example")
	if err := auth.Login(httptest.NewRecorder(), request, "admin", testPassword); !errors.Is(err, ErrForbidden) {
		t.Fatalf("origin: %v", err)
	}
	request.Header.Set("Origin", testOrigin)
	if err := auth.Login(httptest.NewRecorder(), request, "admin", "wrong password"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("password: %v", err)
	}
	first := loginAdmin(t, auth)
	request.AddCookie(first)
	response := httptest.NewRecorder()
	if err := auth.Login(response, request, "admin", testPassword); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.CSRFToken(requestWithCookie(http.MethodGet, first)); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("old session: %v", err)
	}
	second := response.Result().Cookies()[0]
	if _, err := database.Exec(`UPDATE auth_sessions SET expires_at = ?`, time.Now().Add(-time.Second).Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.CSRFToken(requestWithCookie(http.MethodGet, second)); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expired session: %v", err)
	}
}

func TestCSRFTokensAreBoundToOneSession(t *testing.T) {
	auth, _ := testAuth(t)
	setupAdmin(t, auth)
	first := loginAdmin(t, auth)
	second := loginAdmin(t, auth)
	csrf, err := auth.CSRFToken(requestWithCookie(http.MethodGet, first))
	if err != nil {
		t.Fatal(err)
	}
	request := requestWithCookie(http.MethodPost, second)
	request.Header.Set("Origin", testOrigin)
	request.Header.Set(CSRFHeader, csrf)
	if err := auth.authorize(request); !errors.Is(err, ErrForbidden) {
		t.Fatalf("another session's token accepted: %v", err)
	}
	csrf, err = auth.CSRFToken(requestWithCookie(http.MethodGet, second))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set(CSRFHeader, csrf)
	request.Header.Add(CSRFHeader, csrf)
	if err := auth.authorize(request); !errors.Is(err, ErrForbidden) {
		t.Fatalf("duplicate CSRF header accepted: %v", err)
	}
	request.Header.Del(CSRFHeader)
	request.Header.Set(CSRFHeader, csrf)
	request.AddCookie(second)
	if err := auth.authorize(request); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("duplicate session cookie accepted: %v", err)
	}
}

func TestRateLimitPersistsAndIsAtomic(t *testing.T) {
	auth, database := testAuth(t)
	other, err := New(database, testOrigin)
	if err != nil {
		t.Fatal(err)
	}
	var wait sync.WaitGroup
	results := make(chan error, 20)
	for index := 0; index < 20; index++ {
		wait.Add(1)
		go func() { defer wait.Done(); results <- other.limit(context.Background(), "login", 10) }()
	}
	wait.Wait()
	close(results)
	allowed, limited := 0, 0
	for err := range results {
		switch {
		case err == nil:
			allowed++
		case errors.Is(err, ErrRateLimited):
			limited++
		default:
			t.Fatal(err)
		}
	}
	if allowed != 10 || limited != 10 {
		t.Fatalf("allowed %d limited %d", allowed, limited)
	}
	if err := auth.limit(context.Background(), "login", 10); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("limit not shared: %v", err)
	}
	if _, err := database.Exec(`UPDATE auth_rate_limits SET window_start = ?`, time.Now().Add(-time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	if err := auth.limit(context.Background(), "login", 10); err != nil {
		t.Fatalf("window did not reset: %v", err)
	}
}

func TestPublicRateLimits(t *testing.T) {
	auth, _ := testAuth(t)
	for index := 0; index < 5; index++ {
		if err := auth.Setup(context.Background(), "invalid", "admin", testPassword); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("setup %d: %v", index, err)
		}
	}
	if err := auth.Setup(context.Background(), "invalid", "admin", testPassword); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("setup limit: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, testOrigin+"/login", nil)
	request.Header.Set("Origin", testOrigin)
	for index := 0; index < 10; index++ {
		if err := auth.Login(httptest.NewRecorder(), request, strings.Repeat("a", 129), testPassword); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("login %d: %v", index, err)
		}
	}
	if err := auth.Login(httptest.NewRecorder(), request, "admin", testPassword); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("login limit: %v", err)
	}
}

func TestConcurrentBootstrapConsumption(t *testing.T) {
	auth, _ := testAuth(t)
	token, err := auth.IssueBootstrapToken(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for index := 0; index < 2; index++ {
		go func() { results <- auth.Setup(context.Background(), token, "admin", testPassword) }()
	}
	first, second := <-results, <-results
	if !((first == nil && errors.Is(second, ErrUnauthorized)) || (second == nil && errors.Is(first, ErrUnauthorized))) {
		t.Fatalf("expected one successful setup: %v, %v", first, second)
	}
}

func TestRecoveryRejectsStaleLoginAndConcurrentRecovery(t *testing.T) {
	auth, database := testAuth(t)
	setupAdmin(t, auth)
	cookie := loginAdmin(t, auth)
	var oldHash string
	if err := database.QueryRow(`SELECT password_hash FROM auth_admin WHERE id = 1`).Scan(&oldHash); err != nil {
		t.Fatal(err)
	}
	results := make(chan struct {
		token string
		err   error
	}, 2)
	for index := 0; index < 2; index++ {
		go func() {
			token, err := auth.RecoverAdministrator(context.Background())
			results <- struct {
				token string
				err   error
			}{token, err}
		}()
	}
	first, second := <-results, <-results
	if first.err != nil {
		first, second = second, first
	}
	if first.err != nil || !errors.Is(second.err, ErrNotSetup) || second.token != "" {
		t.Fatalf("concurrent recovery: %v, %v", first.err, second.err)
	}
	if _, err := auth.CSRFToken(requestWithCookie(http.MethodGet, cookie)); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("old session remains valid: %v", err)
	}
	if err := auth.Setup(context.Background(), first.token, "admin", testPassword); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, testOrigin+"/login", nil)
	if err := auth.createSession(request, make([]byte, 32), time.Now(), "admin", oldHash); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("stale login created a session: %v", err)
	}
	var count int
	if err := database.QueryRow(`SELECT count(*) FROM auth_sessions`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("stale sessions: %d, %v", count, err)
	}
}

func TestRecoveryRollsBackOnFailure(t *testing.T) {
	auth, database := testAuth(t)
	setupAdmin(t, auth)
	cookie := loginAdmin(t, auth)
	if _, err := database.Exec(`INSERT INTO auth_bootstrap (id, token_hash, expires_at) VALUES (1, ?, ?)`, []byte("previous token hash"), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	testdb.RejectWrites(t, database,
		`CREATE TRIGGER reject_recovery BEFORE INSERT ON auth_bootstrap BEGIN SELECT RAISE(ABORT, 'rejected'); END`,
		`CREATE TRIGGER reject_recovery BEFORE INSERT ON auth_bootstrap FOR EACH ROW EXECUTE FUNCTION test_reject_write()`)
	if token, err := auth.RecoverAdministrator(context.Background()); err == nil || token != "" {
		t.Fatalf("failed recovery returned token or no error: %v", err)
	}
	if _, err := auth.CSRFToken(requestWithCookie(http.MethodGet, cookie)); err != nil {
		t.Fatalf("session lost after rollback: %v", err)
	}
	if _, err := auth.IssueBootstrapToken(context.Background()); !errors.Is(err, ErrAlreadySetup) {
		t.Fatalf("administrator lost after rollback: %v", err)
	}
	var count int
	if err := database.QueryRow(`SELECT count(*) FROM auth_rate_limits`).Scan(&count); err != nil || count == 0 {
		t.Fatalf("rate limits lost after rollback: %d, %v", count, err)
	}
	var stored []byte
	if err := database.QueryRow(`SELECT token_hash FROM auth_bootstrap WHERE id = 1`).Scan(&stored); err != nil || string(stored) != "previous token hash" {
		t.Fatalf("previous token lost after rollback: %v", err)
	}
}

func TestDatabasePersistenceAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.db")
	database, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(context.Background(), database, "../../migrations"); err != nil {
		database.Close()
		t.Fatal(err)
	}
	auth, err := New(database, testOrigin)
	if err != nil {
		database.Close()
		t.Fatal(err)
	}
	setupAdmin(t, auth)
	cookie := loginAdmin(t, auth)
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	database, err = db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	auth, err = New(database, testOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.CSRFToken(requestWithCookie(http.MethodGet, cookie)); err != nil {
		t.Fatalf("session lost across reopen: %v", err)
	}
	if _, err := auth.IssueBootstrapToken(context.Background()); !errors.Is(err, ErrAlreadySetup) {
		t.Fatalf("administrator lost across reopen: %v", err)
	}
	loginAdmin(t, auth)
}
