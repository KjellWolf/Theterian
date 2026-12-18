package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"thetherian/internal/auth"
	"thetherian/internal/config"
	"thetherian/internal/db"
	"thetherian/internal/pki"
	"thetherian/internal/webtls"
)

func TestServerProcessHelper(t *testing.T) {
	if os.Getenv("THETHERIAN_SERVER_TEST_PROCESS") != "1" {
		return
	}
	main()
}

func TestListenerNetwork(t *testing.T) {
	for _, test := range []struct {
		address string
		network string
	}{
		{":443", "tcp4"},
		{"0.0.0.0:443", "tcp4"},
		{"127.0.0.1:443", "tcp4"},
		{"[::]:443", "tcp6"},
		{"[2001:db8::1]:443", "tcp6"},
		{"localhost:443", "tcp"},
	} {
		network, err := listenerNetwork(test.address)
		if err != nil {
			t.Errorf("listenerNetwork(%q): %v", test.address, err)
		} else if network != test.network {
			t.Errorf("listenerNetwork(%q) = %q, want %q", test.address, network, test.network)
		}
	}
	if _, err := listenerNetwork("invalid"); err == nil {
		t.Fatal("invalid listener address accepted")
	}
}

func TestWebConfigurationAndPersistence(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"WEB_TLS_DIR", "WEB_TLS_NAMES", "BROWSER_ORIGIN", "BROWSER_ORIGINS", "WEB_PROXY_HTTP_ADDR"} {
		t.Setenv(key, "")
	}
	t.Setenv("DB_PATH", filepath.Join(dir, "database.db"))
	settings, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if settings.BrowserOrigin != "https://127.0.0.1" || len(settings.BrowserOrigins) != 1 || settings.BrowserOrigins[0] != settings.BrowserOrigin || settings.WebProxyHTTPAddr != "" || settings.WebTLSDir != filepath.Join(dir, "webtls") {
		t.Fatalf("unexpected web defaults: %+v", settings)
	}
	t.Setenv("BROWSER_ORIGIN", "https://direct.example:8443")
	t.Setenv("BROWSER_ORIGINS", " https://proxy.example, https://other.example:443 ")
	t.Setenv("WEB_TLS_NAMES", "localhost, 127.0.0.1,10.10.0.35")
	settings, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(settings.BrowserOrigins) != 3 || settings.BrowserOrigins[1] != "https://proxy.example" || settings.BrowserOrigins[2] != "https://other.example:443" {
		t.Fatalf("unexpected browser origins: %q", settings.BrowserOrigins)
	}
	options, err := webTLSOptions(settings)
	if err != nil {
		t.Fatal(err)
	}
	first, err := webtls.LoadOrCreate(settings.WebTLSDir, options)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"localhost", "127.0.0.1", "10.10.0.35", "direct.example"} {
		if err := first.Leaf.VerifyHostname(name); err != nil {
			t.Errorf("missing SAN %q: %v", name, err)
		}
	}
	if first.Leaf.VerifyHostname("proxy.example") == nil {
		t.Fatal("proxy origin was included in direct web SANs")
	}
	second, err := webtls.LoadOrCreate(settings.WebTLSDir, options)
	if err != nil || !bytes.Equal(first.Certificate[0], second.Certificate[0]) {
		t.Fatalf("web certificate changed on reload: %v", err)
	}
	settings.WebTLSNames = append(settings.WebTLSNames, "changed.example")
	options, err = webTLSOptions(settings)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := webtls.LoadOrCreate(settings.WebTLSDir, options); err == nil {
		t.Fatal("changed SAN configuration unexpectedly replaced certificate")
	}
}

func TestServerRequiresAgentPKIAndClosesOnListenFailure(t *testing.T) {
	migrations, err := filepath.Abs("../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"missing CA", "missing server certificate", "listen failure"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			pkiDir := filepath.Join(dir, "pki")
			if mode != "missing CA" {
				ca, err := pki.Init(pkiDir, 48*time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				if mode == "listen failure" {
					if _, err := ca.IssueServer(nil, []net.IP{net.ParseIP("127.0.0.1")}, 24*time.Hour); err != nil {
						t.Fatal(err)
					}
				}
			}
			occupied, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer occupied.Close()
			web, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			webAddress := web.Addr().String()
			web.Close()
			command := exec.Command(os.Args[0], "-test.run=^TestServerProcessHelper$")
			command.Env = append(os.Environ(), "THETHERIAN_SERVER_TEST_PROCESS=1", "DATABASE_TYPE=sqlite", "DB_PATH="+filepath.Join(dir, "db"), "PKI_DIR="+pkiDir, "MIGRATIONS_DIR="+migrations, "WEB_TLS_DIR="+filepath.Join(dir, "webtls"), "WEB_TLS_NAMES=localhost,127.0.0.1", "BROWSER_ORIGIN=https://127.0.0.1", "BROWSER_ORIGINS=", "WEB_PROXY_HTTP_ADDR=", "WEB_HTTPS_ADDR="+webAddress, "AGENT_DEPLOY_ADDR="+occupied.Addr().String(), "AGENT_CONNECTION_ADDR=127.0.0.1:0")
			output, err := command.CombinedOutput()
			if err == nil {
				t.Fatalf("server unexpectedly started: %s", output)
			}
			message := map[string]string{"missing CA": "load CA", "missing server certificate": "load server certificate", "listen failure": "listen"}[mode]
			if !bytes.Contains(output, []byte(message)) {
				t.Fatalf("missing error %q: %s", message, output)
			}
			if mode == "listen failure" {
				listener, err := net.Listen("tcp", webAddress)
				if err != nil {
					t.Fatalf("web listener was not released: %v", err)
				}
				listener.Close()
			}
		})
	}
}

type serverFixture struct {
	addresses   []string
	httpAddress string
	database    string
	origin      string
	ca          *pki.Authority
	client      *http.Client
	agentClient *http.Client
	webTLSDir   string
	proxyAddr   string
}

func startServer(t *testing.T) serverFixture {
	return startServerWithProxy(t, "")
}

func startServerWithProxy(t *testing.T, proxyOrigin string) serverFixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agent-binary"), []byte("integration-agent-binary"), 0600); err != nil {
		t.Fatal(err)
	}
	ca, err := pki.Init(filepath.Join(dir, "pki"), 48*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ca.IssueServer(nil, []net.IP{net.ParseIP("127.0.0.1")}, 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	adminAddress := reservation.Addr().String()
	httpReservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpAddress := httpReservation.Addr().String()
	t.Cleanup(func() { _ = httpReservation.Close() })
	if err := reservation.Close(); err != nil {
		t.Fatal(err)
	}
	migrations, err := filepath.Abs("../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	origin := "https://" + adminAddress
	command := exec.Command(os.Args[0], "-test.run=^TestServerProcessHelper$")
	command.Env = append(os.Environ(),
		"THETHERIAN_SERVER_TEST_PROCESS=1",
		"DATABASE_TYPE=sqlite",
		"DB_PATH="+filepath.Join(dir, "server.db"),
		"PKI_DIR="+filepath.Join(dir, "pki"),
		"MIGRATIONS_DIR="+migrations,
		"AGENT_BINARY_PATH="+filepath.Join(dir, "agent-binary"),
		"WEB_HTTP_ADDR="+httpAddress,
		"WEB_HTTPS_ADDR="+adminAddress,
		"WEB_TLS_DIR="+filepath.Join(dir, "webtls"),
		"WEB_TLS_NAMES=localhost,127.0.0.1,web.example",
		"WEB_PROXY_HTTP_ADDR=",
		"BROWSER_ORIGINS=",
		"AGENT_DEPLOY_ADDR=127.0.0.1:0",
		"AGENT_CONNECTION_ADDR=127.0.0.1:0",
		"BROWSER_ORIGIN="+origin,
	)
	if proxyOrigin != "" {
		command.Env = append(command.Env, "WEB_PROXY_HTTP_ADDR=127.0.0.1:0", "BROWSER_ORIGINS="+proxyOrigin+",https://second-proxy.example")
	}
	output, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	command.Stderr = command.Stdout
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	var outputMu sync.Mutex
	var allOutput strings.Builder
	scanDone := make(chan struct{})
	t.Cleanup(func() {
		if err := command.Process.Signal(syscall.SIGTERM); err != nil {
			t.Errorf("signal server: %v", err)
		}
		finished := make(chan error, 1)
		go func() { finished <- command.Wait() }()
		select {
		case err := <-finished:
			<-scanDone
			if err != nil {
				outputMu.Lock()
				t.Errorf("server exit: %v\n%s", err, allOutput.String())
				outputMu.Unlock()
			}
		case <-time.After(5 * time.Second):
			_ = command.Process.Kill()
			<-finished
			t.Error("server shutdown timed out")
		}
	})
	lines := make(chan string, 64)
	go func() {
		defer close(scanDone)
		scanner := bufio.NewScanner(output)
		for scanner.Scan() {
			outputMu.Lock()
			allOutput.WriteString(scanner.Text() + "\n")
			outputMu.Unlock()
			select {
			case lines <- scanner.Text():
			default:
			}
		}
		close(lines)
	}()
	var addresses []string
	var proxyAddress string
	expectedListeners := 3
	if proxyOrigin != "" {
		expectedListeners++
	}
	deadline := time.NewTimer(20 * time.Second)
	defer deadline.Stop()
	var logs []string
	for len(addresses)+lenBool(proxyAddress != "") < expectedListeners {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("server exited before startup: %s", strings.Join(logs, "\n"))
			}
			logs = append(logs, line)
			var entry struct {
				Message string `json:"msg"`
				Address string `json:"address"`
			}
			if json.Unmarshal([]byte(line), &entry) == nil && entry.Message == "TLS listener started" {
				addresses = append(addresses, entry.Address)
			} else if entry.Message == "proxy HTTP listener started" {
				proxyAddress = entry.Address
			}
		case <-deadline.C:
			t.Fatalf("server startup timed out: %s", strings.Join(logs, "\n"))
		}
	}
	if err := httpReservation.Close(); err != nil {
		t.Fatal(err)
	}
	agentRoots := x509.NewCertPool()
	if !agentRoots.AppendCertsFromPEM(ca.CAPEM()) {
		t.Fatal("could not trust test CA")
	}
	webPEM, err := os.ReadFile(filepath.Join(dir, "webtls", "web.pem"))
	if err != nil {
		t.Fatal(err)
	}
	webRoots := x509.NewCertPool()
	if !webRoots.AppendCertsFromPEM(webPEM) {
		t.Fatal("could not trust web certificate")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: webRoots, MinVersion: tls.VersionTLS13}}
	agentTransport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: agentRoots, MinVersion: tls.VersionTLS13}}
	t.Cleanup(transport.CloseIdleConnections)
	t.Cleanup(agentTransport.CloseIdleConnections)
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return serverFixture{addresses: addresses, httpAddress: httpAddress, database: filepath.Join(dir, "server.db"), origin: origin, ca: ca, webTLSDir: filepath.Join(dir, "webtls"), proxyAddr: proxyAddress, client: &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: noRedirect}, agentClient: &http.Client{Transport: agentTransport, Timeout: 5 * time.Second, CheckRedirect: noRedirect}}
}

func lenBool(value bool) int {
	if value {
		return 1
	}
	return 0
}

func TestServerListeners(t *testing.T) {
	server := startServer(t)
	connection, err := net.DialTimeout("tcp", server.httpAddress, time.Second)
	if err == nil {
		connection.Close()
		t.Fatalf("disabled HTTP listener is accepting connections on %s", server.httpAddress)
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("unexpected disabled HTTP listener error: %v", err)
	}
	seen := make(map[string]bool)
	for _, address := range server.addresses {
		if seen[address] || strings.HasSuffix(address, ":0") {
			t.Fatalf("invalid or duplicate listener address %q", address)
		}
		seen[address] = true
		connection, err := net.DialTimeout("tcp", address, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if err := connection.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Fprintf(connection, "GET / HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", address); err != nil {
			t.Fatal(err)
		}
		response, err := http.ReadResponse(bufio.NewReader(connection), nil)
		if err == nil {
			body, readErr := io.ReadAll(response.Body)
			response.Body.Close()
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("plaintext on %s returned %d", address, response.StatusCode)
			}
			if readErr != nil || !bytes.Contains(body, []byte("Client sent an HTTP request to an HTTPS server")) {
				t.Fatalf("unexpected plaintext response on %s: %q, %v", address, body, readErr)
			}
		} else if netError, ok := err.(net.Error); ok && netError.Timeout() {
			t.Fatalf("plaintext request timed out on %s: %v", address, err)
		}
		connection.Close()
	}
	response, err := server.client.Get(server.origin + "/_auth/login")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.TLS == nil || response.TLS.Version != tls.VersionTLS13 {
		t.Fatalf("admin TLS: status=%d TLS=%v", response.StatusCode, response.TLS)
	}
	webCertificate := response.TLS.PeerCertificates[0]
	for _, name := range []string{"localhost", "127.0.0.1", "web.example"} {
		if err := webCertificate.VerifyHostname(name); err != nil {
			t.Errorf("missing web SAN %q: %v", name, err)
		}
	}
	for name, check := range map[string]struct {
		client *http.Client
		target string
	}{
		"agent CA cannot trust web":               {server.agentClient, server.origin + "/_auth/login"},
		"web certificate cannot trust enrollment": {server.client, "https://" + server.addresses[1] + "/api/deployment/agent"},
		"web certificate cannot trust agent":      {server.client, "https://" + server.addresses[2] + "/api/agents"},
	} {
		result, err := check.client.Get(check.target)
		if err == nil {
			result.Body.Close()
			t.Errorf("%s: unexpected successful TLS handshake", name)
		}
	}
	for _, check := range []struct {
		client *http.Client
		target string
	}{
		{server.client, server.origin + "/_auth/login"},
		{server.agentClient, "https://" + server.addresses[1] + "/api/deployment/agent"},
	} {
		transport := check.client.Transport.(*http.Transport).Clone()
		requested := false
		transport.TLSClientConfig.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			requested = true
			return &tls.Certificate{}, nil
		}
		result, err := (&http.Client{Transport: transport, Timeout: 5 * time.Second}).Get(check.target)
		if err != nil {
			t.Fatal(err)
		}
		result.Body.Close()
		transport.CloseIdleConnections()
		if requested {
			t.Errorf("%s requested an agent client certificate", check.target)
		}
	}
	for name, config := range map[string]*tls.Config{
		"wrong server name": {RootCAs: server.client.Transport.(*http.Transport).TLSClientConfig.RootCAs, ServerName: "wrong.example", MinVersion: tls.VersionTLS13},
		"untrusted CA":      {RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS13},
		"TLS 1.2":           {RootCAs: server.client.Transport.(*http.Transport).TLSClientConfig.RootCAs, MaxVersion: tls.VersionTLS12},
	} {
		transport := &http.Transport{TLSClientConfig: config}
		client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
		result, err := client.Get(server.origin + "/_auth/login")
		if err == nil {
			result.Body.Close()
			t.Errorf("%s unexpectedly succeeded", name)
		}
		transport.CloseIdleConnections()
	}
}

func TestServerReverseProxy(t *testing.T) {
	var backend http.Handler
	proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(response http.ResponseWriter, req *http.Request) {
		backend.ServeHTTP(response, req)
	}))
	proxy.StartTLS()
	t.Cleanup(proxy.Close)
	server := startServerWithProxy(t, proxy.URL)
	target, err := url.Parse("http://" + server.proxyAddr)
	if err != nil {
		t.Fatal(err)
	}
	backend = httputil.NewSingleHostReverseProxy(target)
	client := proxy.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	webPEM, err := os.ReadFile(filepath.Join(server.webTLSDir, "web.pem"))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(webPEM)
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := certificate.VerifyHostname("second-proxy.example"); err == nil {
		t.Fatal("proxy-only origin was included in web certificate")
	}

	database, err := db.Open(server.database)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	manager, err := auth.New(database, proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := manager.IssueBootstrapToken(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Origin": proxy.URL, "Content-Type": "application/x-www-form-urlencoded"}
	setup := url.Values{"token": {bootstrap}, "username": {"admin"}, "password": {"correct-horse-battery"}}.Encode()
	login := url.Values{"username": {"admin"}, "password": {"correct-horse-battery"}}.Encode()
	response, body := request(t, client, "GET", proxy.URL+"/_auth/login", "", nil, nil)
	expectStatus(t, response, body, http.StatusOK)
	response, body = request(t, client, "POST", proxy.URL+"/_auth/setup", setup, map[string]string{"Origin": "https://evil.example", "Content-Type": "application/x-www-form-urlencoded", "X-Forwarded-Proto": "https", "X-Forwarded-Host": strings.TrimPrefix(proxy.URL, "https://")}, nil)
	expectStatus(t, response, body, http.StatusForbidden)
	response, body = request(t, client, "POST", proxy.URL+"/_auth/setup", setup, headers, nil)
	expectStatus(t, response, body, http.StatusSeeOther)
	response, body = request(t, client, "POST", proxy.URL+"/_auth/login", login, headers, nil)
	expectStatus(t, response, body, http.StatusSeeOther)
	cookies := response.Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].Name != auth.CookieName {
		t.Fatalf("invalid proxy session cookie: %+v", cookies)
	}
	response, body = request(t, client, "GET", proxy.URL+"/api/agents", "", nil, cookies[0])
	expectStatus(t, response, body, http.StatusOK)
	response, body = request(t, client, "GET", proxy.URL+"/_auth/csrf", "", nil, cookies[0])
	expectStatus(t, response, body, http.StatusOK)
	var csrf struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &csrf); err != nil || csrf.Token == "" {
		t.Fatalf("invalid proxy CSRF response: %s (%v)", body, err)
	}
	response, body = request(t, client, "POST", proxy.URL+"/api/admin/enrollment-tokens", `{"ttl_seconds":60}`, map[string]string{"Origin": "https://second-proxy.example", "Content-Type": "application/json", auth.CSRFHeader: csrf.Token}, cookies[0])
	expectStatus(t, response, body, http.StatusForbidden)
	response, body = request(t, client, "POST", proxy.URL+"/api/admin/enrollment-tokens", `{"ttl_seconds":60}`, map[string]string{"Origin": proxy.URL, "Content-Type": "application/json", auth.CSRFHeader: csrf.Token}, cookies[0])
	expectStatus(t, response, body, http.StatusCreated)
	response, body = request(t, client, "GET", proxy.URL+"/_auth/login", "", map[string]string{"Host": "evil.example", "X-Forwarded-Host": strings.TrimPrefix(proxy.URL, "https://"), "X-Forwarded-Proto": "https"}, nil)
	expectStatus(t, response, body, http.StatusForbidden)
	response, body = request(t, http.DefaultClient, "GET", "http://"+server.proxyAddr+"/_auth/login", "", map[string]string{"Host": "second-proxy.example"}, nil)
	expectStatus(t, response, body, http.StatusOK)
	response, body = request(t, http.DefaultClient, "GET", "http://"+server.proxyAddr+"/_auth/login", "", map[string]string{"Host": "second-proxy.example:443"}, nil)
	expectStatus(t, response, body, http.StatusForbidden)
}

func request(t *testing.T, client *http.Client, method, target, body string, headers map[string]string, cookie *http.Cookie) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range headers {
		if name == "Host" {
			req.Host = value
		} else {
			req.Header.Set(name, value)
		}
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	response, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	return response, data
}

func expectStatus(t *testing.T, response *http.Response, body []byte, expected int) {
	t.Helper()
	if response.StatusCode != expected {
		t.Fatalf("%s %s: status=%d want=%d body=%s", response.Request.Method, response.Request.URL.Path, response.StatusCode, expected, body)
	}
}

func makeCSR(t *testing.T) (string, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "untrusted-agent-name"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})), key
}

func certificateClient(t *testing.T, base *http.Client, certificate tls.Certificate) *http.Client {
	t.Helper()
	transport := base.Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.Certificates = []tls.Certificate{certificate}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: base.Timeout, CheckRedirect: base.CheckRedirect}
}

func TestServerBrowserAndAgentLifecycle(t *testing.T) {
	server := startServer(t)
	admin := server.origin
	enrollment := "https://" + server.addresses[1]
	agent := "https://" + server.addresses[2]
	database, err := db.Open(server.database)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	manager, err := auth.New(database, server.origin)
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := manager.IssueBootstrapToken(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	formHeaders := map[string]string{"Origin": admin, "Content-Type": "application/x-www-form-urlencoded"}
	setup := url.Values{"token": {bootstrap}, "username": {"admin"}, "password": {"correct-horse-battery"}}.Encode()
	login := url.Values{"username": {"admin"}, "password": {"correct-horse-battery"}}.Encode()
	response, body := request(t, server.client, "GET", admin+"/api/agents", "", nil, nil)
	expectStatus(t, response, body, http.StatusUnauthorized)
	for _, path := range []string{
		"/api/library/configs",
		"/api/library/runbooks/example/export?version=1",
		"/api/tasks/example/logs",
		"/api/tasks/example/report.pdf",
	} {
		response, body = request(t, server.client, "GET", admin+path, "", nil, nil)
		if response.StatusCode != http.StatusUnauthorized {
			t.Errorf("anonymous access to %s: got %d, want %d (%s)", path, response.StatusCode, http.StatusUnauthorized, body)
		}
	}
	response, body = request(t, server.agentClient, "GET", enrollment+"/api/deployment/agent", "", nil, nil)
	expectStatus(t, response, body, http.StatusOK)
	if string(body) != "integration-agent-binary" {
		t.Fatalf("unexpected enrollment download: %q", body)
	}
	response, body = request(t, server.client, "GET", admin+"/agents", "", map[string]string{"Accept": "text/html"}, nil)
	expectStatus(t, response, body, http.StatusSeeOther)
	if response.Header.Get("Location") != "/_auth/login" {
		t.Fatalf("navigation redirect: %q", response.Header.Get("Location"))
	}
	response, body = request(t, server.client, "GET", admin+"/_auth/setup", "", map[string]string{"Host": "evil.example", "X-Forwarded-Host": server.addresses[0]}, nil)
	expectStatus(t, response, body, http.StatusForbidden)
	response, body = request(t, server.client, "POST", admin+"/_auth/setup", setup, map[string]string{"Origin": "https://evil.example", "Content-Type": "application/x-www-form-urlencoded"}, nil)
	expectStatus(t, response, body, http.StatusForbidden)
	response, body = request(t, server.client, "POST", admin+"/_auth/setup", setup, formHeaders, nil)
	expectStatus(t, response, body, http.StatusSeeOther)
	if response.Header.Get("Location") != "/_auth/login" {
		t.Fatalf("setup redirect: %q", response.Header.Get("Location"))
	}
	response, body = request(t, server.client, "POST", admin+"/_auth/setup", setup, formHeaders, nil)
	expectStatus(t, response, body, http.StatusBadRequest)
	response, body = request(t, server.client, "POST", admin+"/_auth/login", "username=admin&password=incorrect-password", formHeaders, nil)
	expectStatus(t, response, body, http.StatusBadRequest)
	if bytes.Contains(body, []byte("incorrect-password")) {
		t.Fatal("login response leaked password")
	}
	response, body = request(t, server.client, "POST", admin+"/_auth/login", login, formHeaders, nil)
	expectStatus(t, response, body, http.StatusSeeOther)
	cookies := response.Cookies()
	if response.Header.Get("Location") != "/" || len(cookies) != 1 || cookies[0].Name != auth.CookieName || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Path != "/" || cookies[0].Domain != "" {
		t.Fatalf("invalid login redirect or cookie: location=%q cookies=%+v", response.Header.Get("Location"), cookies)
	}
	cookie := cookies[0]
	response, body = request(t, server.client, "GET", admin+"/_auth/csrf", "", nil, cookie)
	expectStatus(t, response, body, http.StatusOK)
	var csrf struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &csrf); err != nil || csrf.Token == "" || response.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("invalid CSRF response: %s (%v)", body, err)
	}
	tokenPath := admin + "/api/admin/enrollment-tokens"
	for _, headers := range []map[string]string{
		{"Origin": admin, "Content-Type": "application/json"},
		{"Origin": "https://evil.example", "Content-Type": "application/json", auth.CSRFHeader: csrf.Token},
		{"Origin": admin, "Content-Type": "application/json", auth.CSRFHeader: "wrong"},
		{"Content-Type": "application/json", auth.CSRFHeader: csrf.Token},
	} {
		response, body = request(t, server.client, "POST", tokenPath, `{"ttl_seconds":60}`, headers, cookie)
		expectStatus(t, response, body, http.StatusForbidden)
	}
	var tokenCount int
	if err := database.QueryRow(`SELECT COUNT(*) FROM enrollment_tokens`).Scan(&tokenCount); err != nil || tokenCount != 0 {
		t.Fatalf("forbidden token requests changed database: count=%d error=%v", tokenCount, err)
	}
	adminHeaders := map[string]string{"Origin": admin, "Content-Type": "application/json", auth.CSRFHeader: csrf.Token}
	response, body = request(t, server.client, "POST", tokenPath, `{"ttl_seconds":60}`, adminHeaders, cookie)
	expectStatus(t, response, body, http.StatusCreated)
	var token struct {
		Token     string `json:"token"`
		ExpiresAt int64  `json:"expires_at"`
	}
	if err := json.Unmarshal(body, &token); err != nil || token.Token == "" || token.ExpiresAt <= time.Now().Unix() || response.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("invalid token response: %s (%v)", body, err)
	}
	csr, key := makeCSR(t)
	payload, err := json.Marshal(map[string]any{"csr": csr, "hostname": "integration-host", "primary_ip": "127.0.0.1", "os_family": "linux", "tags": []string{"integration"}})
	if err != nil {
		t.Fatal(err)
	}
	enrollmentHeaders := map[string]string{"Content-Type": "application/json", "X-Enrollment-Token": token.Token}
	response, body = request(t, server.agentClient, "POST", enrollment+"/api/enrollment", string(payload), map[string]string{"Content-Type": "application/json", "X-Enrollment-Token": "wrong"}, nil)
	expectStatus(t, response, body, http.StatusUnauthorized)
	response, body = request(t, server.agentClient, "POST", enrollment+"/api/enrollment", string(payload), enrollmentHeaders, nil)
	expectStatus(t, response, body, http.StatusCreated)
	var enrolled struct {
		ID          string `json:"id"`
		Status      string `json:"status"`
		Certificate string `json:"certificate"`
		CA          string `json:"ca_certificate"`
		ExpiresAt   int64  `json:"expires_at"`
	}
	if err := json.Unmarshal(body, &enrolled); err != nil || enrolled.ID == "" || enrolled.Status != "pending" || enrolled.CA != string(server.ca.CAPEM()) || enrolled.ExpiresAt <= time.Now().Unix() || response.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("invalid enrollment response: %s (%v)", body, err)
	}
	block, rest := pem.Decode([]byte(enrolled.Certificate))
	if block == nil || block.Type != "CERTIFICATE" || len(rest) != 0 {
		t.Fatal("invalid enrolled certificate PEM")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(server.ca.CAPEM()) {
		t.Fatal("invalid CA")
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil || leaf.Subject.CommonName != enrolled.ID || leaf.NotAfter.Unix() != enrolled.ExpiresAt {
		t.Fatalf("invalid issued identity: %v", err)
	}
	var persistedHostname, persistedIP, persistedStatus, metadata string
	var certificateCount int
	if err := database.QueryRow(`SELECT hostname, primary_ip, status, metadata_json FROM agents WHERE id = ?`, enrolled.ID).Scan(&persistedHostname, &persistedIP, &persistedStatus, &metadata); err != nil {
		t.Fatal(err)
	}
	var details struct {
		OSFamily string   `json:"os_family"`
		Tags     []string `json:"tags"`
	}
	if err := json.Unmarshal([]byte(metadata), &details); err != nil || persistedHostname != "integration-host" || persistedIP != "127.0.0.1" || persistedStatus != "pending" || details.OSFamily != "linux" || len(details.Tags) != 1 || details.Tags[0] != "integration" {
		t.Fatalf("invalid persisted agent: hostname=%q ip=%q status=%q metadata=%s error=%v", persistedHostname, persistedIP, persistedStatus, metadata, err)
	}
	certificateHash := sha256.Sum256(leaf.Raw)
	if err := database.QueryRow(`SELECT COUNT(*) FROM agent_certificates WHERE agent_id = ? AND fingerprint = ? AND revoked_at IS NULL`, enrolled.ID, hex.EncodeToString(certificateHash[:])).Scan(&certificateCount); err != nil || certificateCount != 1 {
		t.Fatalf("invalid certificate mapping: count=%d error=%v", certificateCount, err)
	}
	var usedTokens int
	if err := database.QueryRow(`SELECT COUNT(*) FROM enrollment_tokens WHERE used_at IS NOT NULL`).Scan(&usedTokens); err != nil || usedTokens != 1 {
		t.Fatalf("enrollment token not consumed: count=%d error=%v", usedTokens, err)
	}
	response, body = request(t, server.agentClient, "POST", enrollment+"/api/enrollment", string(payload), enrollmentHeaders, nil)
	expectStatus(t, response, body, http.StatusUnauthorized)
	agentClient := certificateClient(t, server.agentClient, tls.Certificate{Certificate: [][]byte{block.Bytes}, PrivateKey: key})
	for name, client := range map[string]*http.Client{"missing": server.agentClient} {
		response, err := client.Post(agent+"/api/agents", "application/json", strings.NewReader(`{"hostname":"integration-host"}`))
		if err == nil {
			response.Body.Close()
			t.Fatalf("%s client certificate accepted: %d", name, response.StatusCode)
		}
	}
	foreignCA, err := pki.Init(filepath.Join(t.TempDir(), "foreign"), 48*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	foreignCSR, foreignKey := makeCSR(t)
	foreignPEM, err := foreignCA.SignClientCSR([]byte(foreignCSR), "foreign", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	foreignBlock, _ := pem.Decode(foreignPEM)
	if foreignBlock == nil {
		t.Fatal("invalid foreign certificate")
	}
	foreignClient := certificateClient(t, server.agentClient, tls.Certificate{Certificate: [][]byte{foreignBlock.Bytes}, PrivateKey: foreignKey})
	foreignClient.Transport.(*http.Transport).TLSClientConfig.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		return &tls.Certificate{Certificate: [][]byte{foreignBlock.Bytes}, PrivateKey: foreignKey}, nil
	}
	response, err = foreignClient.Post(agent+"/api/agents", "application/json", strings.NewReader(`{"hostname":"integration-host"}`))
	if err == nil {
		response.Body.Close()
		t.Fatalf("foreign CA certificate accepted: %d", response.StatusCode)
	}
	unmappedCSR, unmappedKey := makeCSR(t)
	unmappedPEM, err := server.ca.SignClientCSR([]byte(unmappedCSR), enrolled.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	unmappedBlock, _ := pem.Decode(unmappedPEM)
	if unmappedBlock == nil {
		t.Fatal("invalid unmapped certificate")
	}
	unmappedClient := certificateClient(t, server.agentClient, tls.Certificate{Certificate: [][]byte{unmappedBlock.Bytes}, PrivateKey: unmappedKey})
	response, body = request(t, unmappedClient, "POST", agent+"/api/agents", `{"hostname":"integration-host"}`, map[string]string{"Content-Type": "application/json"}, nil)
	expectStatus(t, response, body, http.StatusUnauthorized)
	response, body = request(t, agentClient, "POST", agent+"/api/agents", `{"hostname":"integration-host","agent_id":"spoof"}`, map[string]string{"Content-Type": "application/json"}, nil)
	expectStatus(t, response, body, http.StatusOK)
	var heartbeat map[string]any
	if err := json.Unmarshal(body, &heartbeat); err != nil || heartbeat["id"] != enrolled.ID || heartbeat["status"] != "pending" || len(heartbeat) != 2 {
		t.Fatalf("invalid pending heartbeat: %s (%v)", body, err)
	}
	response, body = request(t, agentClient, "POST", agent+"/api/tasks/test/logs", `{"run_id":"test"}`, map[string]string{"Content-Type": "application/json"}, nil)
	expectStatus(t, response, body, http.StatusForbidden)
	response, body = request(t, agentClient, "GET", agent+"/api/deployment/agent", "", nil, nil)
	expectStatus(t, response, body, http.StatusForbidden)
	response, body = request(t, server.client, "POST", admin+"/api/agents/"+enrolled.ID+"/approve", "", adminHeaders, cookie)
	expectStatus(t, response, body, http.StatusOK)
	var approval struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &approval); err != nil || approval.Status != "approved" {
		t.Fatalf("invalid approval: %s (%v)", body, err)
	}
	if err := database.QueryRow(`SELECT status FROM agents WHERE id = ?`, enrolled.ID).Scan(&persistedStatus); err != nil || persistedStatus != "approved" {
		t.Fatalf("approval not persisted: status=%q error=%v", persistedStatus, err)
	}
	response, body = request(t, agentClient, "POST", agent+"/api/agents", `{"hostname":"integration-host","agent_id":"spoof"}`, map[string]string{"Content-Type": "application/json"}, nil)
	expectStatus(t, response, body, http.StatusOK)
	if err := json.Unmarshal(body, &heartbeat); err != nil || heartbeat["id"] != enrolled.ID || heartbeat["status"] != "approved" {
		t.Fatalf("invalid approved heartbeat: %s (%v)", body, err)
	}
	response, body = request(t, agentClient, "GET", agent+"/api/deployment/agent", "", nil, nil)
	expectStatus(t, response, body, http.StatusOK)
	if string(body) != "integration-agent-binary" {
		t.Fatalf("unexpected approved agent download: %q", body)
	}
	for _, test := range []struct {
		client               *http.Client
		method, target, body string
		headers              map[string]string
		cookie               *http.Cookie
		status               int
	}{
		{server.client, "POST", admin + "/api/enrollment", string(payload), map[string]string{"Origin": admin, "Content-Type": "application/json", auth.CSRFHeader: csrf.Token, "X-Enrollment-Token": token.Token}, cookie, http.StatusMethodNotAllowed},
		{server.agentClient, "GET", enrollment + "/_auth/login", "", nil, cookie, http.StatusNotFound},
		{server.agentClient, "POST", enrollment + "/api/admin/enrollment-tokens", `{"ttl_seconds":60}`, adminHeaders, cookie, http.StatusNotFound},
		{server.agentClient, "POST", enrollment + "/api/agents", `{}`, nil, cookie, http.StatusNotFound},
		{agentClient, "GET", agent + "/_auth/login", "", nil, cookie, http.StatusNotFound},
		{agentClient, "POST", agent + "/api/admin/enrollment-tokens", `{"ttl_seconds":60}`, adminHeaders, cookie, http.StatusNotFound},
		{agentClient, "POST", agent + "/api/enrollment", string(payload), enrollmentHeaders, cookie, http.StatusNotFound},
	} {
		response, body = request(t, test.client, test.method, test.target, test.body, test.headers, test.cookie)
		expectStatus(t, response, body, test.status)
	}
	response, body = request(t, server.client, "POST", admin+"/_auth/logout", "", map[string]string{"Origin": admin}, cookie)
	expectStatus(t, response, body, http.StatusForbidden)
	response, body = request(t, server.client, "POST", admin+"/_auth/logout", "", adminHeaders, cookie)
	expectStatus(t, response, body, http.StatusNoContent)
	if len(response.Cookies()) != 1 || response.Cookies()[0].MaxAge >= 0 {
		t.Fatal("logout did not expire cookie")
	}
	response, body = request(t, server.client, "GET", admin+"/api/agents", "", nil, cookie)
	expectStatus(t, response, body, http.StatusUnauthorized)
}
