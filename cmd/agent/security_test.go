package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"thetherian/internal/db"
	"thetherian/internal/http/api"
	"thetherian/internal/pki"
)

func TestHTTPSOrigin(t *testing.T) {
	for _, address := range []string{"http://example.com", "example.com", "https://user@example.com", "https://example.com/path", "https://example.com?token=x", "https://example.com/#fragment"} {
		if _, err := httpsOrigin(address); err == nil {
			t.Errorf("accepted %q", address)
		}
	}
	if origin, err := httpsOrigin("https://example.com:443/"); err != nil || origin != "https://example.com:443" {
		t.Fatalf("valid origin: %q, %v", origin, err)
	}
}

func TestRealEnrollmentAndRenewal(t *testing.T) {
	directory := t.TempDir()
	database, err := db.Open(filepath.Join(directory, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := db.Migrate(context.Background(), database, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	ca, err := pki.Init(filepath.Join(directory, "pki"), 72*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	security, err := api.NewAgentSecurity(api.New(database, "", "", directory), ca)
	if err != nil {
		t.Fatal(err)
	}
	admin := http.NewServeMux()
	security.RegisterAdmin(admin)
	tokenResponse := httptest.NewRecorder()
	admin.ServeHTTP(tokenResponse, httptest.NewRequest(http.MethodPost, "/api/admin/enrollment-tokens", strings.NewReader(`{"ttl_seconds":60}`)))
	var token struct {
		Token string `json:"token"`
	}
	if tokenResponse.Code != http.StatusCreated || json.Unmarshal(tokenResponse.Body.Bytes(), &token) != nil || token.Token == "" {
		t.Fatalf("token response: %s", tokenResponse.Body.String())
	}
	var enrollmentRequests atomic.Int32
	enrollmentHandler := security.EnrollmentHandler()
	enrollment := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		enrollmentRequests.Add(1)
		enrollmentHandler.ServeHTTP(response, request)
	}))
	defer enrollment.Close()
	var requestsMu sync.Mutex
	requests := make(map[string]int)
	agentHandler := security.AgentHandler()
	agentServer := httptest.NewUnstartedServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.TLS == nil || len(request.TLS.PeerCertificates) == 0 {
			t.Error("agent request did not present a client certificate")
		}
		requestsMu.Lock()
		requests[request.URL.Path]++
		requestsMu.Unlock()
		agentHandler.ServeHTTP(response, request)
	}))
	agentServer.TLS = security.AgentTLSConfig()
	agentServer.StartTLS()
	defer agentServer.Close()
	caFile := filepath.Join(directory, "server-ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: enrollment.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	configuration := agentConfig{ServerAddress: agentServer.URL, EnrollmentAddress: enrollment.URL, ServerCAFile: caFile, IdentityFile: filepath.Join(directory, "identity.json")}
	wrongCA := filepath.Join(directory, "wrong-ca.pem")
	if err := os.WriteFile(wrongCA, ca.CAPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	incorrect := configuration
	incorrect.ServerCAFile = wrongCA
	if _, err := loadSecureAgent(incorrect, token.Token); err == nil {
		t.Fatal("enrollment accepted wrong server CA")
	}
	digest := sha256.Sum256(enrollment.Certificate().RawSubjectPublicKeyInfo)
	correctPin := "sha256//" + base64.StdEncoding.EncodeToString(digest[:])
	t.Setenv("THETHERIAN_SERVER_SPKI_PIN", "sha256//AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	if _, err := loadSecureAgent(configuration, token.Token); err == nil || !strings.Contains(err.Error(), "pin mismatch") {
		t.Fatalf("enrollment accepted wrong pin: %v", err)
	}
	if enrollmentRequests.Load() != 0 {
		t.Fatal("token request reached server with wrong pin")
	}
	t.Setenv("THETHERIAN_SERVER_SPKI_PIN", "invalid")
	if _, err := loadSecureAgent(configuration, token.Token); err == nil || !strings.Contains(err.Error(), "invalid enrollment server SPKI pin") {
		t.Fatalf("enrollment accepted malformed pin: %v", err)
	}
	t.Setenv("THETHERIAN_SERVER_SPKI_PIN", correctPin)
	agent, err := loadSecureAgent(configuration, token.Token)
	if err != nil {
		t.Fatal(err)
	}
	configuration.security = agent
	defer agent.transport.CloseIdleConnections()
	info, err := os.Stat(configuration.IdentityFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("identity mode: %v %v", info, err)
	}
	id := agent.identity.ID
	if id == "" || agent.cert.Leaf.Subject.CommonName != id {
		t.Fatalf("identity mismatch: %q", id)
	}
	tampered := agent.identity
	tampered.ID = "different-id"
	if _, err := parseIdentity(tampered); err == nil {
		t.Fatal("accepted certificate with a different identity")
	}
	if err := os.Chmod(configuration.IdentityFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSecureAgent(configuration, ""); err == nil {
		t.Fatal("accepted identity file readable by other users")
	}
	if err := os.Chmod(configuration.IdentityFile, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _, _, _, err := register(configuration, id); err != nil || got != id {
		t.Fatalf("pending heartbeat: %q %v", got, err)
	}
	if _, _, _, _, err := register(configuration, "wrong-id"); err == nil {
		t.Fatal("heartbeat accepted wrong identity")
	}
	plainTLS := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.WriteHeader(http.StatusOK)
	}))
	defer plainTLS.Close()
	configuration.ServerAddress = plainTLS.URL
	if _, _, _, _, err := register(configuration, id); err == nil || !strings.Contains(err.Error(), "did not request an agent certificate") {
		t.Fatalf("server without client authentication: %v", err)
	}
	configuration.ServerAddress = agentServer.URL
	configuration.IdentityFile = filepath.Join(directory, "second.json")
	if _, err := loadSecureAgent(configuration, token.Token); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("reused token: %v", err)
	}
	configuration.IdentityFile = agent.path
	for _, statement := range []string{
		`INSERT INTO plays (id,name,source_type,content_yaml,content_sha256) VALUES ('pending-play','pending-play','local','test','hash')`,
		`INSERT INTO tasks (id,play_id,status,target_type,target_id,created_by) VALUES ('pending-task','pending-play','assigned','agent',?,'admin')`,
		`INSERT INTO task_runs (id,task_id,agent_id,status) VALUES ('pending-run','pending-task',?,'assigned')`,
		`INSERT INTO agent_operations (id,agent_id,kind,task_run_id,status,sequence_no) VALUES ('pending-op',?,'task','pending-run','queued',1)`,
	} {
		var execErr error
		if strings.Contains(statement, "?") {
			_, execErr = database.Exec(statement, id)
		} else {
			_, execErr = database.Exec(statement)
		}
		if execErr != nil {
			t.Fatal(execErr)
		}
	}
	shortLeaf := *agent.cert.Leaf
	shortLeaf.NotAfter = time.Now().Add(time.Hour)
	agent.cert.Leaf = &shortLeaf
	oldCertificate := agent.identity.Certificate
	if err := agent.renew(configuration); err != nil {
		t.Fatalf("pending renewal: %v", err)
	}
	if agent.identity.ID != id || agent.identity.Certificate == oldCertificate {
		t.Fatal("pending renewal did not preserve ID and replace certificate")
	}
	if got, upgrade, task, reboot, err := register(configuration, id); err != nil || got != id || upgrade != nil || task != nil || reboot != nil {
		t.Fatalf("pending heartbeat after renewal: id=%q upgrade=%v task=%v reboot=%v err=%v", got, upgrade, task, reboot, err)
	}
	var operationStatus string
	if err := database.QueryRow(`SELECT status FROM agent_operations WHERE id = 'pending-op'`).Scan(&operationStatus); err != nil || operationStatus != "queued" {
		t.Fatalf("pending operation status: %q %v", operationStatus, err)
	}
	if _, err := database.Exec(`DELETE FROM agent_operations WHERE id = 'pending-op'`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`UPDATE agents SET status = 'approved' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	oldCertificate = agent.identity.Certificate
	shortLeaf = *agent.cert.Leaf
	shortLeaf.NotAfter = time.Now().Add(time.Hour)
	agent.cert.Leaf = &shortLeaf
	if err := agent.renew(configuration); err != nil {
		t.Fatalf("approved renewal: %v", err)
	}
	if agent.identity.ID != id || agent.identity.Certificate == oldCertificate {
		t.Fatal("renewal did not preserve ID and replace certificate")
	}
	reloaded, err := loadSecureAgent(configuration, "")
	if err != nil || reloaded.identity.Certificate != agent.identity.Certificate {
		t.Fatalf("persisted renewal: %v", err)
	}
	defer reloaded.transport.CloseIdleConnections()
	if got, _, _, _, err := register(configuration, id); err != nil || got != id {
		t.Fatalf("renewed heartbeat: %q %v", got, err)
	}
	task := taskCommand{ID: "task", RunID: "run", AgentID: id}
	postTaskLog(configuration, task, "stdout", "info", "message", nil)
	postTaskResult(configuration, task.ID, map[string]any{"run_id": task.RunID})
	finishReboot(configuration, id, rebootCommand{TaskID: task.ID, RunID: task.RunID})
	_ = postRebootIntent(configuration, task, nil, nil)
	cancelReboot(configuration, task)
	_ = reportUpgrade(configuration, id, "upgrade", nil)
	requestsMu.Lock()
	for _, path := range []string{"/api/agents", "/api/agents/renew", "/api/tasks/task/logs", "/api/tasks/task/result", "/api/tasks/task/reboot/result", "/api/tasks/task/reboot", "/api/tasks/task/reboot/cancel", "/api/upgrades/upgrade/agents/" + id + "/result"} {
		if requests[path] == 0 {
			t.Errorf("missing mTLS request to %s", path)
		}
	}
	requestsMu.Unlock()
	upgradeServer := httptest.NewUnstartedServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.TLS == nil || len(request.TLS.PeerCertificates) == 0 {
			t.Error("upgrade request did not present a client certificate")
		}
		_, _ = response.Write([]byte("incorrect binary"))
	}))
	upgradeServer.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: security.AgentTLSConfig().ClientCAs}
	upgradeServer.StartTLS()
	defer upgradeServer.Close()
	configuration.UpgradeAddress = upgradeServer.URL
	err = upgradeAgent(configuration, id, upgradeCommand{ServerURL: upgradeServer.URL, SHA256: strings.Repeat("0", 64)}, "config")
	if err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("upgrade digest: %v", err)
	}
	var redirected bool
	redirectTarget := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) { redirected = true }))
	defer redirectTarget.Close()
	redirectServer := httptest.NewUnstartedServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		http.Redirect(response, request, redirectTarget.URL, http.StatusTemporaryRedirect)
	}))
	redirectServer.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: security.AgentTLSConfig().ClientCAs}
	redirectServer.StartTLS()
	defer redirectServer.Close()
	configuration.UpgradeAddress = redirectServer.URL
	err = upgradeAgent(configuration, id, upgradeCommand{ServerURL: redirectServer.URL, SHA256: strings.Repeat("0", 64)}, "config")
	if err == nil || !strings.Contains(err.Error(), "307") || redirected {
		t.Fatalf("upgrade redirect err=%v redirected=%v", err, redirected)
	}
	configuration.ServerCAFile = wrongCA
	wrong, err := loadSecureAgent(configuration, "")
	if err != nil {
		t.Fatal(err)
	}
	defer wrong.transport.CloseIdleConnections()
	configuration.security = wrong
	if _, _, _, _, err := register(configuration, id); err == nil {
		t.Fatal("heartbeat accepted wrong server CA")
	}
}

func TestEnrollmentRedirectDoesNotLeakToken(t *testing.T) {
	var leaked bool
	target := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		leaked = request.Header.Get("X-Enrollment-Token") != ""
	}))
	defer target.Close()
	redirect := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		http.Redirect(response, request, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	directory := t.TempDir()
	caFile := filepath.Join(directory, "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: redirect.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := enroll(agentConfig{EnrollmentAddress: redirect.URL, ServerCAFile: caFile, IdentityFile: filepath.Join(directory, "identity")}, "secret")
	if err == nil || !strings.Contains(err.Error(), "307") || leaked {
		t.Fatalf("redirect err=%v leaked=%v", err, leaked)
	}
}

func TestUpgradeRejectsUntrustedInstruction(t *testing.T) {
	configuration := agentConfig{UpgradeAddress: "https://trusted.example"}
	for _, command := range []upgradeCommand{
		{ServerURL: "http://trusted.example", SHA256: strings.Repeat("a", 64)},
		{ServerURL: "https://other.example", SHA256: strings.Repeat("a", 64)},
		{ServerURL: "https://trusted.example"},
	} {
		if err := upgradeAgent(configuration, "agent", command, "config"); err == nil {
			t.Fatalf("accepted upgrade: %+v", command)
		}
	}
	if err := upgradeAgent(agentConfig{}, "agent", upgradeCommand{ServerURL: "https://trusted.example", SHA256: strings.Repeat("a", 64)}, "config"); err == nil {
		t.Fatal("accepted upgrade without configured upgrade_address")
	}
}

func TestConfigRequiresTLS(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.conf")
	for _, content := range []string{
		"server_address=http://agent.example\nenrollment_address=https://enroll.example\nserver_ca_file=ca\nidentity_file=id\n",
		"server_address=https://agent.example\nenrollment_address=http://enroll.example\nserver_ca_file=ca\nidentity_file=id\n",
		"server_address=https://agent.example\nenrollment_address=https://enroll.example\nidentity_file=id\n",
		"server_address=https://agent.example\nenrollment_address=https://enroll.example\nserver_ca_file=ca\nidentity_file=id\nupgrade_address=https://user@example.com\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig(path); err == nil {
			t.Fatalf("accepted configuration: %q", content)
		}
	}
}
