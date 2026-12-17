package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func browserRequest(handler http.Handler, method, path string, form url.Values, cookie *http.Cookie, origin, csrf string) *httptest.ResponseRecorder {
	var body string
	if form != nil {
		body = form.Encode()
	}
	request := httptest.NewRequest(method, testOrigin+path, strings.NewReader(body))
	if form != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if cookie != nil {
		request.AddCookie(cookie)
	}
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	if csrf != "" {
		request.Header.Set(CSRFHeader, csrf)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestBrowserHandlerLifecycle(t *testing.T) {
	manager, _ := testAuth(t)
	calls := 0
	handler := manager.BrowserHandler(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		calls++
		response.WriteHeader(http.StatusNoContent)
	}))
	token, err := manager.IssueBootstrapToken(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	setup := url.Values{"token": {token}, "username": {"admin"}, "password": {testPassword}}
	login := url.Values{"username": {"admin"}, "password": {testPassword}}
	for _, path := range []string{"/_auth/login", "/_auth/setup"} {
		response := browserRequest(handler, http.MethodGet, path, nil, nil, "", "")
		if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Referrer-Policy") != "same-origin" || !strings.Contains(response.Body.String(), `method="post"`) {
			t.Fatalf("public form %s: %d %v", path, response.Code, response.Header())
		}
	}
	response := browserRequest(handler, http.MethodGet, "/api/agents", nil, nil, "", "")
	if response.Code != http.StatusUnauthorized || calls != 0 {
		t.Fatalf("unauthenticated API: %d, calls %d", response.Code, calls)
	}
	request := httptest.NewRequest(http.MethodGet, testOrigin+"/dashboard", nil)
	request.Header.Set("Accept", "text/html")
	page := httptest.NewRecorder()
	handler.ServeHTTP(page, request)
	if page.Code != http.StatusSeeOther || page.Header().Get("Location") != "/_auth/login" {
		t.Fatalf("navigation: %d %s", page.Code, page.Header().Get("Location"))
	}
	response = browserRequest(handler, http.MethodPost, "/_auth/setup", setup, nil, "https://evil.example", "")
	if response.Code != http.StatusForbidden {
		t.Fatalf("setup origin: %d", response.Code)
	}
	response = browserRequest(handler, http.MethodPost, "/_auth/setup", setup, nil, testOrigin, "")
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/_auth/login" {
		t.Fatalf("setup: %d %s", response.Code, response.Body.String())
	}
	response = browserRequest(handler, http.MethodPost, "/_auth/login", url.Values{"username": {"admin"}, "password": {"wrong-secret"}}, nil, testOrigin, "")
	if response.Code != http.StatusBadRequest || strings.Contains(response.Body.String(), "wrong-secret") || strings.Contains(response.Body.String(), "admin</") {
		t.Fatalf("invalid login leaked input: %d %s", response.Code, response.Body.String())
	}
	response = browserRequest(handler, http.MethodPost, "/_auth/login", login, nil, testOrigin, "")
	if response.Code != http.StatusSeeOther || len(response.Result().Cookies()) != 1 {
		t.Fatalf("login: %d %s", response.Code, response.Body.String())
	}
	cookie := response.Result().Cookies()[0]
	if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("insecure cookie: %+v", cookie)
	}
	response = browserRequest(handler, http.MethodGet, "/_auth/csrf", nil, cookie, "", "")
	var data struct{ Token string }
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(response.Body.Bytes(), &data) != nil || data.Token == "" {
		t.Fatalf("csrf: %d %s", response.Code, response.Body.String())
	}
	for _, test := range []struct{ origin, csrf string }{{testOrigin, ""}, {"https://evil.example", data.Token}, {testOrigin, "wrong"}} {
		response = browserRequest(handler, http.MethodPost, "/api/agents", nil, cookie, test.origin, test.csrf)
		if response.Code != http.StatusForbidden || calls != 0 {
			t.Fatalf("unsafe request accepted: %d, calls %d", response.Code, calls)
		}
	}
	response = browserRequest(handler, http.MethodPost, "/api/agents", nil, cookie, testOrigin, data.Token)
	if response.Code != http.StatusNoContent || calls != 1 {
		t.Fatalf("authorized request: %d, calls %d", response.Code, calls)
	}
	passwordRequest := httptest.NewRequest(http.MethodPost, testOrigin+"/_auth/password", bytes.NewBufferString(`{"current_password":"`+testPassword+`","new_password":"a different secure password"}`))
	passwordRequest.Header.Set("Origin", testOrigin)
	passwordRequest.Header.Set("Content-Type", "application/json")
	passwordRequest.Header.Set(CSRFHeader, data.Token)
	passwordRequest.AddCookie(cookie)
	passwordResponse := httptest.NewRecorder()
	handler.ServeHTTP(passwordResponse, passwordRequest)
	if passwordResponse.Code != http.StatusNoContent {
		t.Fatalf("password change: %d %s", passwordResponse.Code, passwordResponse.Body.String())
	}
	response = browserRequest(handler, http.MethodPost, "/_auth/logout", nil, cookie, testOrigin, "")
	if response.Code != http.StatusForbidden {
		t.Fatalf("logout without csrf: %d", response.Code)
	}
	response = browserRequest(handler, http.MethodPost, "/_auth/logout", nil, cookie, testOrigin, data.Token)
	if response.Code != http.StatusNoContent || len(response.Result().Cookies()) != 1 || response.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatalf("logout: %d %v", response.Code, response.Result().Cookies())
	}
	response = browserRequest(handler, http.MethodGet, "/api/agents", nil, cookie, "", "")
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session: %d", response.Code)
	}
}

func TestBrowserHandlerRejectsUnsafeInput(t *testing.T) {
	manager, _ := testAuth(t)
	handler := manager.BrowserHandler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unexpected wrapped handler call") }))
	for _, test := range []struct {
		method, target, origin, contentType, body string
		status                                    int
	}{
		{http.MethodPost, "http://admin.example/_auth/login", testOrigin, "application/x-www-form-urlencoded", "username=admin&password=secret", http.StatusForbidden},
		{http.MethodGet, "http://admin.example/_auth/login", "", "", "", http.StatusForbidden},
		{http.MethodPost, "https://other.example/_auth/login", testOrigin, "application/x-www-form-urlencoded", "username=admin&password=secret", http.StatusForbidden},
		{http.MethodPost, testOrigin + "/_auth/login?password=secret", testOrigin, "application/x-www-form-urlencoded", "username=admin&password=secret", http.StatusBadRequest},
		{http.MethodPost, testOrigin + "/_auth/login", "", "application/x-www-form-urlencoded", "username=admin&password=secret", http.StatusForbidden},
		{http.MethodPost, testOrigin + "/_auth/login", testOrigin, "application/json", `{}`, http.StatusBadRequest},
		{http.MethodPost, testOrigin + "/_auth/login", testOrigin, "application/x-www-form-urlencoded", "username=admin&username=other&password=secret", http.StatusBadRequest},
		{http.MethodPost, testOrigin + "/_auth/login", testOrigin, "application/x-www-form-urlencoded", "username=admin&password=" + strings.Repeat("x", browserBodyLimit), http.StatusBadRequest},
		{http.MethodPut, testOrigin + "/_auth/setup", testOrigin, "", "", http.StatusMethodNotAllowed},
		{http.MethodGet, testOrigin + "/_auth/logout", "", "", "", http.StatusMethodNotAllowed},
		{http.MethodGet, testOrigin + "/_auth/unknown", "", "", "", http.StatusNotFound},
	} {
		request := httptest.NewRequest(test.method, test.target, strings.NewReader(test.body))
		request.Header.Set("Origin", test.origin)
		request.Header.Set("Content-Type", test.contentType)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != test.status || response.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: got %d, want %d", test.method, test.target, response.Code, test.status)
		}
	}
}

func TestBrowserHandlersMultipleOrigins(t *testing.T) {
	_, database := testAuth(t)
	const secondOrigin = "https://other.example:8443"
	manager, err := NewWithOrigins(database, []string{testOrigin, secondOrigin})
	if err != nil {
		t.Fatal(err)
	}
	setupAdmin(t, manager)
	calls := 0
	next := http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		calls++
		response.WriteHeader(http.StatusNoContent)
	})
	for _, transport := range []struct {
		name, scheme string
		handler      http.Handler
	}{
		{"direct", "https", manager.BrowserHandler(next)},
		{"proxy", "http", manager.ProxyBrowserHandler(next)},
	} {
		t.Run(transport.name, func(t *testing.T) {
			for _, origin := range []string{testOrigin, secondOrigin} {
				t.Run(origin, func(t *testing.T) {
					host := strings.TrimPrefix(origin, "https://")
					target := transport.scheme + "://" + host
					request := httptest.NewRequest(http.MethodPost, target+"/_auth/login", strings.NewReader(url.Values{"username": {"admin"}, "password": {testPassword}}.Encode()))
					request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					request.Header.Set("Origin", origin)
					request.Header.Set("Forwarded", "host=attacker.example;proto=http")
					request.Header.Set("X-Forwarded-Host", "attacker.example")
					request.Header.Set("X-Forwarded-Proto", "http")
					response := httptest.NewRecorder()
					transport.handler.ServeHTTP(response, request)
					cookies := response.Result().Cookies()
					if response.Code != http.StatusSeeOther || len(cookies) != 1 {
						t.Fatalf("login: %d %s", response.Code, response.Body.String())
					}
					cookie := cookies[0]
					if cookie.Name != CookieName || !cookie.Secure || !cookie.HttpOnly || cookie.Path != "/" || cookie.SameSite != http.SameSiteStrictMode {
						t.Fatalf("cookie: %+v", cookie)
					}
					request = httptest.NewRequest(http.MethodGet, target+"/_auth/csrf", nil)
					request.AddCookie(cookie)
					response = httptest.NewRecorder()
					transport.handler.ServeHTTP(response, request)
					var data struct{ Token string }
					if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &data) != nil || data.Token == "" {
						t.Fatalf("csrf: %d %s", response.Code, response.Body.String())
					}
					otherOrigin := testOrigin
					if origin == testOrigin {
						otherOrigin = secondOrigin
					}
					for _, test := range []struct {
						origin, csrf string
						status       int
					}{
						{otherOrigin, data.Token, http.StatusForbidden},
						{origin, "", http.StatusForbidden},
						{origin, "wrong", http.StatusForbidden},
						{origin, data.Token, http.StatusNoContent},
					} {
						request = httptest.NewRequest(http.MethodPost, target+"/api/agents", nil)
						request.AddCookie(cookie)
						request.Header.Set("Origin", test.origin)
						request.Header.Set(CSRFHeader, test.csrf)
						response = httptest.NewRecorder()
						before := calls
						transport.handler.ServeHTTP(response, request)
						wantCalls := 0
						if test.status == http.StatusNoContent {
							wantCalls = 1
						}
						if response.Code != test.status || calls-before != wantCalls {
							t.Errorf("origin %q csrf %q: status %d, calls %d", test.origin, test.csrf, response.Code, calls-before)
						}
					}
					request = httptest.NewRequest(http.MethodPost, target+"/_auth/logout", nil)
					request.AddCookie(cookie)
					request.Header.Set("Origin", origin)
					request.Header.Set(CSRFHeader, data.Token)
					response = httptest.NewRecorder()
					transport.handler.ServeHTTP(response, request)
					cookies = response.Result().Cookies()
					if response.Code != http.StatusNoContent || len(cookies) != 1 || cookies[0].MaxAge >= 0 || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
						t.Fatalf("logout: %d %v", response.Code, cookies)
					}
					request = httptest.NewRequest(http.MethodGet, target+"/api/agents", nil)
					request.AddCookie(cookie)
					response = httptest.NewRecorder()
					transport.handler.ServeHTTP(response, request)
					if response.Code != http.StatusUnauthorized {
						t.Fatalf("revoked session: %d", response.Code)
					}
				})
			}
		})
	}
}

func TestBrowserHandlersRejectForwardedSpoofing(t *testing.T) {
	_, database := testAuth(t)
	manager, err := NewWithOrigins(database, []string{testOrigin, "https://other.example:8443"})
	if err != nil {
		t.Fatal(err)
	}
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unexpected wrapped handler call") })
	for _, test := range []struct {
		name, target, origin string
		handler              http.Handler
	}{
		{"direct HTTP", "http://admin.example/_auth/login", testOrigin, manager.BrowserHandler(next)},
		{"proxy TLS", "https://admin.example/_auth/login", testOrigin, manager.ProxyBrowserHandler(next)},
		{"direct bad host", "https://attacker.example/_auth/login", testOrigin, manager.BrowserHandler(next)},
		{"proxy bad host", "http://attacker.example/_auth/login", testOrigin, manager.ProxyBrowserHandler(next)},
		{"proxy wrong port", "http://other.example/_auth/login", "https://other.example:8443", manager.ProxyBrowserHandler(next)},
		{"direct cross origin", "https://admin.example/_auth/login", "https://other.example:8443", manager.BrowserHandler(next)},
		{"proxy cross origin", "http://admin.example/_auth/login", "https://other.example:8443", manager.ProxyBrowserHandler(next)},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, test.target, strings.NewReader("username=admin&password=secret"))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			request.Header.Set("Origin", test.origin)
			request.Header.Set("Forwarded", "host=admin.example;proto=https")
			request.Header.Set("X-Forwarded-Host", "admin.example")
			request.Header.Set("X-Forwarded-Proto", "https")
			request.Header.Set("X-Forwarded-Port", "443")
			response := httptest.NewRecorder()
			test.handler.ServeHTTP(response, request)
			if response.Code != http.StatusForbidden {
				t.Errorf("got %d, want %d", response.Code, http.StatusForbidden)
			}
		})
	}
}
