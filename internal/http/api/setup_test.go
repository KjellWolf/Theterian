package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"thetherian/internal/auth"
	"thetherian/internal/testdb"
)

func setupRequest(handler *Handler, body string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	handler.completeSetup(response, httptest.NewRequest(http.MethodPost, "/api/setup", strings.NewReader(body)))
	return response
}

func setupValues(t *testing.T, handler *Handler) map[string]string {
	t.Helper()
	rows, err := handler.db.Query(`SELECT key, value FROM settings WHERE key IN ('server_address', 'language', 'timezone', 'setup_completed')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	values := make(map[string]string)
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			t.Fatal(err)
		}
		values[key] = value
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return values
}

func TestCompleteSetupOnce(t *testing.T) {
	handler, _ := openLibraryHandler(t)
	if _, err := handler.db.Exec(`INSERT INTO settings (key, value) VALUES ('setup_completed', '0')`); err != nil {
		t.Fatal(err)
	}
	first := `{"server_address":"first.example.com","language":"en_US","timezone":"UTC"}`
	second := `{"server_address":"second.example.com","language":"de_DE","timezone":"Europe/Berlin"}`
	if response := setupRequest(handler, `{}`); response.Code != http.StatusBadRequest {
		t.Fatalf("invalid initial setup: %d %s", response.Code, response.Body.String())
	}
	if response := setupRequest(handler, first); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"completed"`) {
		t.Fatalf("first setup: %d %s", response.Code, response.Body.String())
	}
	if response := setupRequest(handler, second); response.Code != http.StatusConflict {
		t.Fatalf("second setup: %d %s", response.Code, response.Body.String())
	}
	if response := setupRequest(handler, `{`); response.Code != http.StatusConflict {
		t.Fatalf("invalid repeated setup: %d %s", response.Code, response.Body.String())
	}
	values := setupValues(t, handler)
	if values["server_address"] != "first.example.com" || values["language"] != "en_US" || values["timezone"] != "UTC" || values["setup_completed"] != "1" {
		t.Fatalf("unexpected settings: %v", values)
	}
}

func TestCompleteSetupConcurrent(t *testing.T) {
	handler, _ := openLibraryHandler(t)
	handler.db.SetMaxOpenConns(20)
	const requests = 16
	start := make(chan struct{})
	responses := make(chan struct {
		index int
		code  int
		body  string
	}, requests)
	var workers sync.WaitGroup
	for index := 0; index < requests; index++ {
		workers.Add(1)
		go func(index int) {
			defer workers.Done()
			<-start
			body := fmt.Sprintf(`{"server_address":"host-%d.example.com","language":"en_US","timezone":"UTC"}`, index)
			response := setupRequest(&Handler{db: handler.db}, body)
			responses <- struct {
				index int
				code  int
				body  string
			}{index, response.Code, response.Body.String()}
		}(index)
	}
	close(start)
	workers.Wait()
	close(responses)
	winner := -1
	for response := range responses {
		switch response.code {
		case http.StatusOK:
			if winner != -1 {
				t.Fatal("multiple setup requests succeeded")
			}
			winner = response.index
		case http.StatusConflict:
		default:
			t.Errorf("request %d: %d %s", response.index, response.code, response.body)
		}
	}
	if winner == -1 {
		t.Fatal("no setup request succeeded")
	}
	values := setupValues(t, handler)
	if values["server_address"] != fmt.Sprintf("host-%d.example.com", winner) || values["language"] != "en_US" || values["timezone"] != "UTC" || values["setup_completed"] != "1" {
		t.Fatalf("unexpected settings: %v", values)
	}
}

func TestCompleteSetupRollback(t *testing.T) {
	handler, _ := openLibraryHandler(t)
	before := setupValues(t, handler)
	testdb.RejectWrites(t, handler.db,
		`CREATE TRIGGER reject_setup BEFORE INSERT ON settings WHEN NEW.key = 'server_address' BEGIN SELECT RAISE(ABORT, 'test failure'); END`,
		`CREATE TRIGGER reject_setup BEFORE INSERT ON settings FOR EACH ROW WHEN (NEW.key = 'server_address') EXECUTE FUNCTION test_reject_write()`)
	body := `{"server_address":"first.example.com","language":"en_US","timezone":"UTC"}`
	if response := setupRequest(handler, body); response.Code != http.StatusInternalServerError {
		t.Fatalf("failed setup: %d %s", response.Code, response.Body.String())
	}
	if values := setupValues(t, handler); !reflect.DeepEqual(values, before) {
		t.Fatalf("setup did not roll back: %v", values)
	}
	testdb.DropTrigger(t, handler.db, "reject_setup", "settings")
	if response := setupRequest(handler, body); response.Code != http.StatusOK {
		t.Fatalf("retry after rollback: %d %s", response.Code, response.Body.String())
	}
}

func TestServerSettingsOmitsInstallCommand(t *testing.T) {
	handler, _ := openLibraryHandler(t)
	response := httptest.NewRecorder()
	handler.getServerSettings(response, httptest.NewRequest(http.MethodGet, "/api/settings/server", nil))
	var settings map[string]string
	if response.Code != http.StatusOK {
		t.Fatalf("settings: %d %s", response.Code, response.Body.String())
	}
	if err := json.Unmarshal(response.Body.Bytes(), &settings); err != nil {
		t.Fatal(err)
	}
	if _, exists := settings["install_command"]; exists {
		t.Fatal("settings expose an install command")
	}
	if settings["setup_completed"] != "false" {
		t.Fatalf("unexpected setup status: %v", settings)
	}
}

func TestValidServerAddressIPv6(t *testing.T) {
	for _, value := range []string{"2001:db8::1", "::1"} {
		if !validServerAddress(value) {
			t.Errorf("valid IPv6 address rejected: %q", value)
		}
	}
	for _, value := range []string{"[::1]", "::1%eth0", "example.com:443"} {
		if validServerAddress(value) {
			t.Errorf("invalid server address accepted: %q", value)
		}
	}
}

func TestValidatedPublicOrigin(t *testing.T) {
	for input, expected := range map[string]string{
		"https://agent.example:44323/": "https://agent.example:44323",
		"https://[2001:db8::1]:8443":   "https://[2001:db8::1]:8443",
		"https://[::1]":                "https://[::1]",
	} {
		if actual, err := validatedPublicOrigin(input); err != nil || actual != expected {
			t.Errorf("origin %q = %q, %v; want %q", input, actual, err, expected)
		}
	}
	for _, value := range []string{"", "http://agent.example", "https://user@agent.example", "https://agent.example/path", "https://agent.example/%2f", "https://agent.example?", "https://agent.example#", "https://agent.example:0", "https://agent.example:65536", "https://agent.example:", "https://agent.example'$(id)", "https://[fe80::1%25eth0]", "https://::1", "https://[agent.example]"} {
		if actual, err := validatedPublicOrigin(value); err == nil {
			t.Errorf("invalid origin %q accepted as %q", value, actual)
		}
	}
}

func TestServerSettingsPublicOrigins(t *testing.T) {
	for _, key := range []string{"AGENT_PUBLIC_ORIGIN", "ENROLLMENT_PUBLIC_ORIGIN", "AGENT_CONNECTION_ADDR", "AGENT_DEPLOY_ADDR"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	handler, _ := openLibraryHandler(t)
	get := func() map[string]string {
		t.Helper()
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "https://attacker.example/api/settings/server", nil)
		request.Header.Set("Forwarded", "host=evil.example;proto=http")
		request.Header.Set("X-Forwarded-Host", "evil.example")
		handler.getServerSettings(response, request)
		var settings map[string]string
		if err := json.Unmarshal(response.Body.Bytes(), &settings); response.Code != http.StatusOK || err != nil {
			t.Fatalf("settings: %d %s: %v", response.Code, response.Body.String(), err)
		}
		return settings
	}
	check := func(agent, enrollment string) {
		t.Helper()
		settings := get()
		if settings["agent_public_origin"] != agent || settings["enrollment_public_origin"] != enrollment {
			t.Fatalf("unexpected origins: %v", settings)
		}
	}
	if _, err := handler.db.Exec(`INSERT INTO settings (key, value) VALUES ('server_address', '2001:db8::1') ON CONFLICT(key) DO UPDATE SET value=excluded.value`); err != nil {
		t.Fatal(err)
	}
	check("https://[2001:db8::1]:44323", "https://[2001:db8::1]:44322")
	t.Setenv("AGENT_CONNECTION_ADDR", ":12345")
	t.Setenv("AGENT_DEPLOY_ADDR", "127.0.0.1:23456")
	check("https://[2001:db8::1]:12345", "https://[2001:db8::1]:23456")
	if _, err := handler.db.Exec(`UPDATE settings SET value='new.example' WHERE key='server_address'`); err != nil {
		t.Fatal(err)
	}
	check("https://new.example:12345", "https://new.example:23456")
	t.Setenv("AGENT_DEPLOY_ADDR", ":0")
	check("", "")
	t.Setenv("AGENT_DEPLOY_ADDR", "127.0.0.1:23456")
	t.Setenv("AGENT_PUBLIC_ORIGIN", "https://agent.example:9443/")
	t.Setenv("ENROLLMENT_PUBLIC_ORIGIN", "https://enroll.example")
	check("https://agent.example:9443", "https://enroll.example")
	handler.upgradeOrigin = "https://upgrade.example:1234"
	check("https://upgrade.example:1234", "https://enroll.example")
	handler.upgradeOrigin = ""
	t.Setenv("AGENT_PUBLIC_ORIGIN", "https://evil.example'$(id)")
	check("", "")
	t.Setenv("AGENT_PUBLIC_ORIGIN", "https://agent.example")
	t.Setenv("ENROLLMENT_PUBLIC_ORIGIN", "")
	check("", "")
	if err := os.Unsetenv("ENROLLMENT_PUBLIC_ORIGIN"); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.db.Exec(`UPDATE settings SET value='bad.example/path' WHERE key='server_address'`); err != nil {
		t.Fatal(err)
	}
	check("", "")
}

func TestServerSettingsRequiresBrowserAuthentication(t *testing.T) {
	handler, _ := openLibraryHandler(t)
	manager, err := auth.New(handler.db, "https://admin.example")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	handler.Register(mux)
	secured := manager.BrowserHandler(mux)
	request := httptest.NewRequest(http.MethodGet, "https://admin.example/api/settings/server", nil)
	response := httptest.NewRecorder()
	secured.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated settings: %d %s", response.Code, response.Body.String())
	}
	token, err := manager.IssueBootstrapToken(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Setup(context.Background(), token, "admin", "a-secure-password"); err != nil {
		t.Fatal(err)
	}
	login := httptest.NewRequest(http.MethodPost, "https://admin.example/_auth/login", nil)
	login.Header.Set("Origin", "https://admin.example")
	loginResponse := httptest.NewRecorder()
	if err := manager.Login(loginResponse, login, "admin", "a-secure-password"); err != nil {
		t.Fatal(err)
	}
	request.AddCookie(loginResponse.Result().Cookies()[0])
	response = httptest.NewRecorder()
	secured.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"agent_public_origin"`) {
		t.Fatalf("authenticated settings: %d %s", response.Code, response.Body.String())
	}
}
