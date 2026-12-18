package api

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"thetherian/deploy"
	"thetherian/internal/pki"
	"thetherian/internal/testdb"
	"thetherian/internal/version"
)

type securityFixture struct {
	handler  *Handler
	security *AgentSecurity
	ca       *pki.Authority
}

func TestPostgresConcurrentTaskClaim(t *testing.T) {
	if os.Getenv("TEST_POSTGRES") == "" {
		t.Skip("requires PostgreSQL")
	}
	handler, _ := openLibraryHandler(t)
	for _, statement := range []string{
		`INSERT INTO agents (id,display_name,hostname,primary_ip,agent_version,certificate_subject,certificate_fingerprint,status) VALUES ('agent','agent','agent','','','','fp','approved')`,
		`INSERT INTO plays (id,name,source_type,content_yaml,content_sha256) VALUES ('play','play','local','test','hash')`,
		`INSERT INTO tasks (id,play_id,status,target_type,target_id,created_by) VALUES ('task','play','queued','agent','agent','admin')`,
		`INSERT INTO task_runs (id,task_id,agent_id,status) VALUES ('run','task','agent','assigned')`,
		`INSERT INTO agent_operations (id,agent_id,kind,task_run_id,status,sequence_no) VALUES ('operation','agent','task','run','queued',1)`,
	} {
		if _, err := handler.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	const workers = 12
	start := make(chan struct{})
	claims := make(chan bool, workers)
	var wait sync.WaitGroup
	for i := 0; i < workers; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			claims <- handler.claimTask("agent") != nil
		}()
	}
	close(start)
	wait.Wait()
	close(claims)
	count := 0
	for claimed := range claims {
		if claimed {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("got %d successful claims, want 1", count)
	}
	response := httptest.NewRecorder()
	handler.listTasks(response, httptest.NewRequest(http.MethodGet, "/api/tasks", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"task"`) {
		t.Fatalf("list tasks: %d %s", response.Code, response.Body.String())
	}
}

func newSecurityFixture(t *testing.T) securityFixture {
	t.Helper()
	handler, _ := openLibraryHandler(t)
	handler.auditDir = t.TempDir()
	ca, err := pki.Init(filepath.Join(t.TempDir(), "pki"), 48*time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	security, err := NewAgentSecurity(handler, ca)
	if err != nil {
		t.Fatal(err)
	}
	return securityFixture{handler, security, ca}
}

func testCSR(t *testing.T) (string, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "untrusted"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})), key
}

func issueTestClient(t *testing.T, fixture securityFixture, id, status string, validity time.Duration, mapped bool) tls.Certificate {
	t.Helper()
	csr, key := testCSR(t)
	certificate, err := fixture.ca.SignClientCSR([]byte(csr), id, validity)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certificate)
	parsed, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if mapped {
		_, err = fixture.handler.db.Exec(`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES (?, ?, ?, '', '', ?, ?, ?)`, id, id, id, id, fingerprint(parsed.Raw), status)
		if err != nil {
			t.Fatal(err)
		}
		_, err = fixture.handler.db.Exec(`INSERT INTO agent_certificates (fingerprint, agent_id, expires_at) VALUES (?, ?, ?)`, fingerprint(parsed.Raw), id, parsed.NotAfter.Unix())
		if err != nil {
			t.Fatal(err)
		}
	}
	return tls.Certificate{Certificate: [][]byte{block.Bytes}, PrivateKey: key, Leaf: parsed}
}

func agentServer(t *testing.T, security *AgentSecurity) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(security.AgentHandler())
	server.TLS = security.AgentTLSConfig()
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

func clientWithCertificate(server *httptest.Server, certificate tls.Certificate) *http.Client {
	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig = transport.TLSClientConfig.Clone()
	transport.TLSClientConfig.Certificates = []tls.Certificate{certificate}
	return &http.Client{Transport: transport}
}

func postTest(t *testing.T, client *http.Client, url string, body []byte, token string) (int, []byte) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("X-Enrollment-Token", token)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, data
}

func createTestToken(t *testing.T, security *AgentSecurity) string {
	t.Helper()
	mux := http.NewServeMux()
	security.RegisterAdmin(mux)
	response := serve(mux, "POST", "/api/admin/enrollment-tokens", []byte(`{"ttl_seconds":60}`))
	if response.Code != http.StatusCreated {
		t.Fatalf("token: %d %s", response.Code, response.Body)
	}
	var result struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result.Token
}

func TestEnrollmentCARequiresTLS(t *testing.T) {
	fixture := newSecurityFixture(t)
	handler := fixture.security.EnrollmentHandler()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/enrollment/ca", nil))
	if response.Code != http.StatusForbidden {
		t.Fatalf("plaintext CA: %d", response.Code)
	}
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	result, err := server.Client().Get(server.URL + "/api/enrollment/ca")
	if err != nil {
		t.Fatal(err)
	}
	defer result.Body.Close()
	body, err := io.ReadAll(result.Body)
	if err != nil || result.StatusCode != http.StatusOK || !bytes.Equal(body, fixture.ca.CAPEM()) || result.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("CA response: status=%d cache=%q err=%v", result.StatusCode, result.Header.Get("Cache-Control"), err)
	}
}

func TestEnrollmentTokenContainsServerPin(t *testing.T) {
	fixture := newSecurityFixture(t)
	server := httptest.NewTLSServer(fixture.security.EnrollmentHandler())
	defer server.Close()
	if err := fixture.security.SetEnrollmentCertificate(server.TLS.Certificates[0]); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	fixture.security.RegisterAdmin(mux)
	response := serve(mux, "POST", "/api/admin/enrollment-tokens", []byte(`{"ttl_seconds":60}`))
	var result struct {
		ServerPin string `json:"server_pin"`
	}
	digest := sha256.Sum256(server.Certificate().RawSubjectPublicKeyInfo)
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.ServerPin != "sha256//"+base64.StdEncoding.EncodeToString(digest[:]) || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("pin response: %s (%v)", response.Body, err)
	}
}

func TestEnrollmentAtomicAndExpiry(t *testing.T) {
	fixture := newSecurityFixture(t)
	server := httptest.NewTLSServer(fixture.security.EnrollmentHandler())
	defer server.Close()
	csr, _ := testCSR(t)
	body, _ := json.Marshal(enrollmentInput{CSR: csr, Hostname: "host", OSFamily: "debian", Tags: []string{"test"}})
	token := createTestToken(t, fixture.security)
	const attempts = 12
	codes := make(chan int, attempts)
	var wait sync.WaitGroup
	for index := 0; index < attempts; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			request, _ := http.NewRequest(http.MethodPost, server.URL+"/api/enrollment", bytes.NewReader(body))
			request.Header.Set("X-Enrollment-Token", token)
			response, err := server.Client().Do(request)
			if err != nil {
				codes <- 0
				return
			}
			io.Copy(io.Discard, response.Body)
			response.Body.Close()
			codes <- response.StatusCode
		}()
	}
	wait.Wait()
	close(codes)
	created := 0
	for code := range codes {
		if code == http.StatusCreated {
			created++
		} else if code != http.StatusUnauthorized {
			t.Errorf("unexpected enrollment status: %d", code)
		}
	}
	if created != 1 {
		t.Fatalf("created %d agents, want 1", created)
	}
	var agents, certificates int
	if err := fixture.handler.db.QueryRow(`SELECT COUNT(*) FROM agents`).Scan(&agents); err != nil {
		t.Fatal(err)
	}
	if err := fixture.handler.db.QueryRow(`SELECT COUNT(*) FROM agent_certificates`).Scan(&certificates); err != nil {
		t.Fatal(err)
	}
	if agents != 1 || certificates != 1 {
		t.Fatalf("agents=%d certificates=%d", agents, certificates)
	}
	expired := createTestToken(t, fixture.security)
	if _, err := fixture.handler.db.Exec(`UPDATE enrollment_tokens SET expires_at = unixepoch() WHERE used_at IS NULL`); err != nil {
		t.Fatal(err)
	}
	if code, _ := postTest(t, server.Client(), server.URL+"/api/enrollment", body, expired); code != http.StatusUnauthorized {
		t.Fatalf("expired token: %d", code)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/enrollment", bytes.NewReader(body))
	request.Header.Set("X-Enrollment-Token", expired)
	response := httptest.NewRecorder()
	fixture.security.EnrollmentHandler().ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("plaintext enrollment: %d", response.Code)
	}
}

func TestPendingEnrollmentDoesNotBlockNextHost(t *testing.T) {
	fixture := newSecurityFixture(t)
	security := fixture.security
	admin := http.NewServeMux()
	security.RegisterAdmin(admin)
	enrollment := httptest.NewTLSServer(security.EnrollmentHandler())
	defer enrollment.Close()

	for index, hostname := range []string{"first-host", "second-host"} {
		created := serve(admin, http.MethodPost, "/api/admin/agent-installs", []byte(`{"ttl_seconds":60,"max_downloads":1}`))
		if created.Code != http.StatusCreated {
			t.Fatalf("create install %d: %d %s", index+1, created.Code, created.Body)
		}
		var install struct {
			Secret string `json:"secret"`
		}
		if err := json.Unmarshal(created.Body.Bytes(), &install); err != nil {
			t.Fatal(err)
		}
		csr, _ := testCSR(t)
		body, _ := json.Marshal(enrollmentInput{CSR: csr, Hostname: hostname})
		if code, response := postTest(t, enrollment.Client(), enrollment.URL+"/api/enrollment", body, install.Secret); code != http.StatusCreated {
			t.Fatalf("enroll host %d: %d %s", index+1, code, response)
		}
	}

	var pending int
	if err := fixture.handler.db.QueryRow(`SELECT COUNT(*) FROM agents WHERE status = 'pending'`).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 2 {
		t.Fatalf("pending agents = %d, want 2", pending)
	}
}

func TestSetAgentGroupsCanRemoveAllAndRollsBackInvalidUpdates(t *testing.T) {
	fixture := newSecurityFixture(t)
	for _, statement := range []string{
		`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES ('grouped-agent', 'Grouped', 'grouped-host', '', '', '', 'grouped-fingerprint', 'approved')`,
		`INSERT INTO groups (id, name) VALUES ('assigned-group', 'Assigned group')`,
		`INSERT INTO groups (id, name) VALUES ('retained-group', 'Retained group')`,
		`INSERT INTO agent_groups (agent_id, group_id) VALUES ('grouped-agent', 'assigned-group')`,
		`INSERT INTO agent_groups (agent_id, group_id) VALUES ('grouped-agent', 'retained-group')`,
	} {
		if _, err := fixture.handler.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/agents/{id}/groups", fixture.handler.setAgentGroups)

	response := serve(mux, http.MethodPut, "/api/agents/grouped-agent/groups", []byte(`{"group_ids":["retained-group"]}`))
	if response.Code != http.StatusNoContent {
		t.Fatalf("remove one group: %d %s", response.Code, response.Body)
	}
	var retained string
	if err := fixture.handler.db.QueryRow(`SELECT group_id FROM agent_groups WHERE agent_id = 'grouped-agent'`).Scan(&retained); err != nil || retained != "retained-group" {
		t.Fatalf("remaining group: group=%q err=%v", retained, err)
	}

	response = serve(mux, http.MethodPut, "/api/agents/grouped-agent/groups", []byte(`{"group_ids":[]}`))
	if response.Code != http.StatusNoContent {
		t.Fatalf("remove all groups: %d %s", response.Code, response.Body)
	}

	if _, err := fixture.handler.db.Exec(`INSERT INTO agent_groups (agent_id, group_id) VALUES ('grouped-agent', 'assigned-group')`); err != nil {
		t.Fatal(err)
	}
	response = serve(mux, http.MethodPut, "/api/agents/grouped-agent/groups", []byte(`{"group_ids":["missing-group"]}`))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid group assignment: %d %s", response.Code, response.Body)
	}
	if err := fixture.handler.db.QueryRow(`SELECT group_id FROM agent_groups WHERE agent_id = 'grouped-agent'`).Scan(new(string)); err != nil {
		t.Fatalf("valid membership was not retained after rollback: %v", err)
	}
}

func TestBuildIDsDoNotCreateSyntheticAgentVersions(t *testing.T) {
	fixture := newSecurityFixture(t)
	for index := 0; index < 3; index++ {
		originalBuild := version.Build
		version.Build = fmt.Sprintf("build-%d", index)
		if got := ensureBuildVersion(); got != version.Agent {
			t.Fatalf("public version for %q = %q, want %q", version.Build, got, version.Agent)
		}
		version.Build = originalBuild
	}
	var count int
	if err := fixture.handler.db.QueryRow(`SELECT COUNT(*) FROM build_versions`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("startup created %d synthetic build versions", count)
	}
	for _, buildID := range []string{"old-build", "current-build", "random-restart-build"} {
		if got := fixture.handler.publicBuildVersion(buildID); got != version.Agent {
			t.Errorf("publicBuildVersion(%q) = %q, want %q", buildID, got, version.Agent)
		}
	}
}

func TestStaleRunningTaskReceivesFailedEndState(t *testing.T) {
	fixture := newSecurityFixture(t)
	stale := time.Now().Add(-61 * time.Minute).Unix()
	for _, statement := range []string{
		`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES ('stale-agent', 'Stale', 'stale-host', '', '', '', 'stale-fingerprint', 'approved')`,
		`INSERT INTO plays (id, name, source_type, content_yaml, content_sha256) VALUES ('stale-play', 'stale-play', 'local', '', '')`,
		`INSERT INTO tasks (id, play_id, status, target_type, target_id, created_by, started_at) VALUES ('stale-task', 'stale-play', 'running', 'agent', 'stale-agent', 'admin', ?)`,
		`INSERT INTO task_runs (id, task_id, agent_id, status, started_at) VALUES ('stale-run', 'stale-task', 'stale-agent', 'running', ?)`,
		`INSERT INTO agent_operations (id, agent_id, kind, task_run_id, status, sequence_no, started_at) VALUES ('stale-operation', 'stale-agent', 'task', 'stale-run', 'running', 1, ?)`,
	} {
		args := []any{}
		if strings.Contains(statement, "?") {
			args = append(args, stale)
		}
		if _, err := fixture.handler.db.Exec(statement, args...); err != nil {
			t.Fatal(err)
		}
	}

	fixture.handler.reapStaleTasks()

	var runStatus, operationStatus, taskStatus string
	var finished sql.NullInt64
	var message string
	if err := fixture.handler.db.QueryRow(`SELECT status, finished_at FROM task_runs WHERE id = 'stale-run'`).Scan(&runStatus, &finished); err != nil {
		t.Fatal(err)
	}
	if err := fixture.handler.db.QueryRow(`SELECT status FROM agent_operations WHERE id = 'stale-operation'`).Scan(&operationStatus); err != nil {
		t.Fatal(err)
	}
	if err := fixture.handler.db.QueryRow(`SELECT status FROM tasks WHERE id = 'stale-task'`).Scan(&taskStatus); err != nil {
		t.Fatal(err)
	}
	if err := fixture.handler.db.QueryRow(`SELECT message FROM task_logs WHERE task_run_id = 'stale-run' AND level = 'error'`).Scan(&message); err != nil {
		t.Fatal(err)
	}
	if runStatus != "failed" || operationStatus != "failed" || taskStatus != "failed" || !finished.Valid {
		t.Fatalf("stale task did not finish: run=%q operation=%q task=%q finished=%v", runStatus, operationStatus, taskStatus, finished)
	}
	if !strings.Contains(message, "no activity for more than 60 minutes") {
		t.Fatalf("unexpected timeout log: %q", message)
	}
}

func TestAgentMTLSAndOwnership(t *testing.T) {
	fixture := newSecurityFixture(t)
	first := issueTestClient(t, fixture, "first", "approved", time.Hour, true)
	second := issueTestClient(t, fixture, "second", "approved", time.Hour, true)
	pending := issueTestClient(t, fixture, "pending", "pending", time.Hour, true)
	unmapped := issueTestClient(t, fixture, "unmapped", "approved", time.Hour, false)
	server := agentServer(t, fixture.security)
	firstClient := clientWithCertificate(server, first)
	secondClient := clientWithCertificate(server, second)
	pendingClient := clientWithCertificate(server, pending)
	unmappedClient := clientWithCertificate(server, unmapped)
	if code, _ := postTest(t, unmappedClient, server.URL+"/api/agents", []byte(`{"hostname":"host"}`), ""); code != http.StatusUnauthorized {
		t.Fatalf("unmapped: %d", code)
	}
	code, body := postTest(t, pendingClient, server.URL+"/api/agents", []byte(`{"hostname":"host","agent_id":"first","certificate_fingerprint":"spoof"}`), "")
	var heartbeat map[string]any
	if err := json.Unmarshal(body, &heartbeat); err != nil {
		t.Fatal(err)
	}
	if code != http.StatusOK || heartbeat["id"] != "pending" || heartbeat["status"] != "pending" || len(heartbeat) != 2 {
		t.Fatalf("pending heartbeat: %d %s", code, body)
	}
	if code, _ := postTest(t, pendingClient, server.URL+"/api/tasks/task/logs", []byte(`{"run_id":"run","message":"x"}`), ""); code != http.StatusForbidden {
		t.Fatalf("pending task: %d", code)
	}
	statements := []string{
		`INSERT INTO plays (id,name,source_type,content_yaml,content_sha256) VALUES ('play','play','local','test','hash')`,
		`INSERT INTO tasks (id,play_id,status,target_type,target_id,created_by) VALUES ('task','play','running','agent','second','admin')`,
		`INSERT INTO task_runs (id,task_id,agent_id,status,started_at) VALUES ('run','task','second','running',unixepoch())`,
		`INSERT INTO agent_operations (id,agent_id,kind,task_run_id,status,sequence_no) VALUES ('op','second','task','run','running',1)`,
		`INSERT INTO upgrades (id,status) VALUES ('upgrade','running')`,
		`INSERT INTO upgrade_agents (id,upgrade_id,agent_id,status) VALUES ('ua','upgrade','second','running')`,
		`INSERT INTO agent_operations (id,agent_id,kind,upgrade_agent_id,status,sequence_no) VALUES ('upop','second','upgrade','ua','running',2)`,
	}
	for _, statement := range statements {
		if _, err := fixture.handler.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/api/tasks/task/logs", "/api/tasks/task/result", "/api/tasks/task/reboot", "/api/tasks/task/reboot/cancel", "/api/tasks/task/reboot/result"} {
		if code, _ := postTest(t, firstClient, server.URL+path, []byte(`{"run_id":"run","agent_id":"second","message":"x","success":true}`), ""); code != http.StatusForbidden {
			t.Errorf("foreign %s: %d", path, code)
		}
	}
	if code, _ := postTest(t, firstClient, server.URL+"/api/upgrades/upgrade/agents/second/result", []byte(`{"success":false}`), ""); code != http.StatusForbidden {
		t.Fatalf("foreign upgrade: %d", code)
	}
	if code, _ := postTest(t, secondClient, server.URL+"/api/tasks/wrong/result", []byte(`{"run_id":"run"}`), ""); code != http.StatusForbidden {
		t.Fatalf("wrong task: %d", code)
	}
	if code, _ := postTest(t, secondClient, server.URL+"/api/tasks/task/reboot/result", []byte(`{"run_id":"run","success":true}`), ""); code != http.StatusForbidden {
		t.Fatalf("reboot outside grace: %d", code)
	}
	if code, _ := postTest(t, secondClient, server.URL+"/api/tasks/task/reboot/cancel", []byte(`{"run_id":"run"}`), ""); code != http.StatusForbidden {
		t.Fatalf("cancel outside grace: %d", code)
	}
	for _, path := range []string{"/api/tasks/task/reboot", "/api/tasks/task/reboot", "/api/tasks/task/reboot/cancel"} {
		if code, _ := postTest(t, secondClient, server.URL+path, []byte(`{"run_id":"run","agent_id":"first"}`), ""); code != http.StatusOK {
			t.Fatalf("own %s with spoofed agent ID: %d", path, code)
		}
	}
	if code, _ := postTest(t, secondClient, server.URL+"/api/tasks/wrong/reboot", []byte(`{"run_id":"run"}`), ""); code != http.StatusForbidden {
		t.Fatalf("wrong task reboot: %d", code)
	}
	if code, _ := postTest(t, secondClient, server.URL+"/api/tasks/task/logs", []byte(`{"run_id":"run","message":"ok"}`), ""); code != http.StatusCreated {
		t.Fatalf("own log: %d", code)
	}
	if code, _ := postTest(t, secondClient, server.URL+"/api/tasks/task/reboot", []byte(`{"run_id":"run"}`), ""); code != http.StatusOK {
		t.Fatalf("reboot start: %d", code)
	}
	if code, _ := postTest(t, secondClient, server.URL+"/api/tasks/task/reboot/result", []byte(`{"run_id":"run","success":true}`), ""); code != http.StatusOK {
		t.Fatalf("reboot result: %d", code)
	}
	var runStatus, operationStatus string
	if err := fixture.handler.db.QueryRow(`SELECT r.status, op.status FROM task_runs r JOIN agent_operations op ON op.task_run_id=r.id WHERE r.id='run'`).Scan(&runStatus, &operationStatus); err != nil || runStatus != "succeeded" || operationStatus != "succeeded" {
		t.Fatalf("reboot completion: run=%q operation=%q err=%v", runStatus, operationStatus, err)
	}
	if _, err := fixture.handler.db.Exec(`UPDATE agent_certificates SET agent_id='second' WHERE agent_id='first'`); err != nil {
		t.Fatal(err)
	}
	if code, _ := postTest(t, firstClient, server.URL+"/api/agents", []byte(`{"hostname":"host"}`), ""); code != http.StatusUnauthorized {
		t.Fatalf("mismatched certificate mapping: %d", code)
	}
	if _, err := fixture.handler.db.Exec(`UPDATE agent_certificates SET agent_id='first' WHERE fingerprint=?`, fingerprint(first.Certificate[0])); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.handler.db.Exec(`UPDATE agent_certificates SET revoked_at=unixepoch() WHERE agent_id='first'`); err != nil {
		t.Fatal(err)
	}
	if code, _ := postTest(t, firstClient, server.URL+"/api/agents", []byte(`{"hostname":"host"}`), ""); code != http.StatusUnauthorized {
		t.Fatalf("revoked: %d", code)
	}
	if _, err := fixture.handler.db.Exec(`UPDATE agents SET status='rejected' WHERE id='pending'`); err != nil {
		t.Fatal(err)
	}
	if code, _ := postTest(t, pendingClient, server.URL+"/api/agents", []byte(`{"hostname":"host"}`), ""); code != http.StatusUnauthorized {
		t.Fatalf("rejected: %d", code)
	}
	legacy := http.NewServeMux()
	fixture.handler.Register(legacy)
	if response := serve(legacy, "POST", "/api/agents", []byte(`{"hostname":"spoof","certificate_fingerprint":"x"}`)); response.Code < 400 {
		t.Fatalf("legacy registration accepted: %d", response.Code)
	}
}

func TestOwnedRebootResumesTask(t *testing.T) {
	fixture := newSecurityFixture(t)
	certificate := issueTestClient(t, fixture, "approved", "approved", time.Hour, true)
	server := agentServer(t, fixture.security)
	client := clientWithCertificate(server, certificate)
	for _, statement := range []string{
		`INSERT INTO plays (id,name,source_type,content_yaml,content_sha256) VALUES ('play','play','local','test','hash')`,
		`INSERT INTO tasks (id,play_id,status,target_type,target_id,created_by) VALUES ('task','play','running','agent','approved','admin')`,
		`INSERT INTO task_runs (id,task_id,agent_id,status,started_at) VALUES ('run','task','approved','running',unixepoch())`,
		`INSERT INTO agent_operations (id,agent_id,kind,task_run_id,status,sequence_no) VALUES ('op','approved','task','run','running',1)`,
	} {
		if _, err := fixture.handler.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if code, data := postTest(t, client, server.URL+"/api/tasks/task/reboot", []byte(`{"run_id":"run","resume":[{"step":1}]}`), ""); code != http.StatusOK {
		t.Fatalf("start reboot: %d %s", code, data)
	}
	code, data := postTest(t, client, server.URL+"/api/agents", []byte(`{"hostname":"host"}`), "")
	var heartbeat struct {
		Reboot *rebootCommand `json:"reboot"`
	}
	if err := json.Unmarshal(data, &heartbeat); code != http.StatusOK || err != nil || heartbeat.Reboot == nil || heartbeat.Reboot.Task == nil || heartbeat.Reboot.RunID != "run" || len(heartbeat.Reboot.Resume) == 0 {
		t.Fatalf("resume heartbeat: %d %s (%v)", code, data, err)
	}
	if code, data := postTest(t, client, server.URL+"/api/tasks/task/reboot/result", []byte(`{"run_id":"run","success":true}`), ""); code != http.StatusOK {
		t.Fatalf("reboot result: %d %s", code, data)
	}
	var runStatus, operationStatus string
	if err := fixture.handler.db.QueryRow(`SELECT r.status, op.status FROM task_runs r JOIN agent_operations op ON op.task_run_id=r.id WHERE r.id='run'`).Scan(&runStatus, &operationStatus); err != nil || runStatus != "running" || operationStatus != "running" {
		t.Fatalf("resumed run: %q %q %v", runStatus, operationStatus, err)
	}
	if code, data := postTest(t, client, server.URL+"/api/tasks/task/result", []byte(`{"run_id":"run","success":true}`), ""); code != http.StatusOK {
		t.Fatalf("task result: %d %s", code, data)
	}
	if err := fixture.handler.db.QueryRow(`SELECT r.status, op.status FROM task_runs r JOIN agent_operations op ON op.task_run_id=r.id WHERE r.id='run'`).Scan(&runStatus, &operationStatus); err != nil || runStatus != "succeeded" || operationStatus != "succeeded" {
		t.Fatalf("completed run: %q %q %v", runStatus, operationStatus, err)
	}
}

func TestEnrollmentRollbackApprovalAndRenewal(t *testing.T) {
	fixture := newSecurityFixture(t)
	server := httptest.NewTLSServer(fixture.security.EnrollmentHandler())
	defer server.Close()
	csr, key := testCSR(t)
	body, _ := json.Marshal(enrollmentInput{CSR: csr, Hostname: "host", PrimaryIP: "127.0.0.1", AgentVersion: "1", OSFamily: "debian", Tags: []string{"test"}})
	token := createTestToken(t, fixture.security)
	testdb.RejectWrites(t, fixture.handler.db,
		`CREATE TRIGGER fail_agent_insert BEFORE INSERT ON agents BEGIN SELECT RAISE(ABORT, 'test failure'); END`,
		`CREATE TRIGGER fail_agent_insert BEFORE INSERT ON agents FOR EACH ROW EXECUTE FUNCTION test_reject_write()`)
	if code, _ := postTest(t, server.Client(), server.URL+"/api/enrollment", body, token); code != http.StatusInternalServerError {
		t.Fatalf("injected failure: %d", code)
	}
	testdb.DropTrigger(t, fixture.handler.db, "fail_agent_insert", "agents")
	code, data := postTest(t, server.Client(), server.URL+"/api/enrollment", body, token)
	if code != http.StatusCreated {
		t.Fatalf("rollback did not restore token: %d %s", code, data)
	}
	var enrolled struct {
		ID          string `json:"id"`
		Certificate string `json:"certificate"`
		Status      string `json:"status"`
	}
	if err := json.Unmarshal(data, &enrolled); err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode([]byte(enrolled.Certificate))
	if block == nil {
		t.Fatal("missing certificate")
	}
	parsed, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Subject.CommonName != enrolled.ID || enrolled.Status != "pending" {
		t.Fatalf("unexpected enrollment: %+v", enrolled)
	}
	var metadata, ip string
	if err := fixture.handler.db.QueryRow(`SELECT metadata_json, primary_ip FROM agents WHERE id=?`, enrolled.ID).Scan(&metadata, &ip); err != nil {
		t.Fatal(err)
	}
	var details map[string]any
	if err := json.Unmarshal([]byte(metadata), &details); err != nil || details["os_family"] != "debian" || ip != "127.0.0.1" {
		t.Fatalf("agent metadata: %s %s %v", metadata, ip, err)
	}
	var groupName string
	if err := fixture.handler.db.QueryRow(`SELECT groups.name FROM groups JOIN agent_groups ON agent_groups.group_id = groups.id WHERE agent_groups.agent_id = ?`, enrolled.ID).Scan(&groupName); err != nil || groupName != "Default" {
		t.Fatalf("default agent group: %q %v", groupName, err)
	}
	agent := agentServer(t, fixture.security)
	client := clientWithCertificate(agent, tls.Certificate{Certificate: [][]byte{block.Bytes}, PrivateKey: key})
	renewCSR, renewKey := testCSR(t)
	renewBody, _ := json.Marshal(map[string]string{"csr": renewCSR, "agent_id": "other"})
	if code, _ := postTest(t, client, agent.URL+"/api/agents/renew", renewBody, ""); code != http.StatusCreated {
		t.Fatalf("pending renewal: %d", code)
	}
	admin := http.NewServeMux()
	fixture.handler.Register(admin)
	if result := serve(admin, "POST", "/api/agents/"+enrolled.ID+"/approve", nil); result.Code != http.StatusOK {
		t.Fatalf("approve: %d", result.Code)
	}
	code, data = postTest(t, client, agent.URL+"/api/agents/renew", renewBody, "")
	if code != http.StatusCreated {
		t.Fatalf("renewal: %d %s", code, data)
	}
	var renewed struct {
		ID          string `json:"id"`
		Certificate string `json:"certificate"`
	}
	if err := json.Unmarshal(data, &renewed); err != nil {
		t.Fatal(err)
	}
	newBlock, _ := pem.Decode([]byte(renewed.Certificate))
	if newBlock == nil || renewed.ID != enrolled.ID {
		t.Fatalf("bad renewal: %s", data)
	}
	renewedClient := clientWithCertificate(agent, tls.Certificate{Certificate: [][]byte{newBlock.Bytes}, PrivateKey: renewKey})
	code, data = postTest(t, renewedClient, agent.URL+"/api/agents", []byte(`{"hostname":"host","agent_id":"other"}`), "")
	var heartbeat map[string]any
	if err := json.Unmarshal(data, &heartbeat); err != nil {
		t.Fatal(err)
	}
	if code != http.StatusOK || heartbeat["id"] != enrolled.ID {
		t.Fatalf("renewed heartbeat: %d %s", code, data)
	}
	var displayedFingerprint string
	if err := fixture.handler.db.QueryRow(`SELECT certificate_fingerprint FROM agents WHERE id=?`, enrolled.ID).Scan(&displayedFingerprint); err != nil || displayedFingerprint != fingerprint(newBlock.Bytes) {
		t.Fatalf("renewed fingerprint: %q, %v", displayedFingerprint, err)
	}
}

func TestAdminRejectAndDeleteRevokeCertificates(t *testing.T) {
	fixture := newSecurityFixture(t)
	server := agentServer(t, fixture.security)
	admin := http.NewServeMux()
	fixture.handler.Register(admin)
	for _, action := range []string{"reject", "delete"} {
		t.Run(action, func(t *testing.T) {
			status := "pending"
			if action == "delete" {
				status = "approved"
			}
			certificate := issueTestClient(t, fixture, action, status, time.Hour, true)
			client := clientWithCertificate(server, certificate)
			csr, key := testCSR(t)
			body, _ := json.Marshal(map[string]string{"csr": csr})
			code, data := postTest(t, client, server.URL+"/api/agents/renew", body, "")
			if code != http.StatusCreated {
				t.Fatalf("renew: %d %s", code, data)
			}
			var renewed struct {
				Certificate string `json:"certificate"`
			}
			if err := json.Unmarshal(data, &renewed); err != nil {
				t.Fatal(err)
			}
			block, _ := pem.Decode([]byte(renewed.Certificate))
			if block == nil {
				t.Fatal("missing renewal certificate")
			}
			renewedClient := clientWithCertificate(server, tls.Certificate{Certificate: [][]byte{block.Bytes}, PrivateKey: key})
			method, path, expected := http.MethodPost, "/api/agents/"+action+"/reject", http.StatusOK
			if action == "delete" {
				method, path, expected = http.MethodDelete, "/api/agents/"+action, http.StatusNoContent
				fixture.handler.upgradeBinaries = map[string][]byte{action: []byte("binary")}
			}
			if response := serve(admin, method, path, nil); response.Code != expected {
				t.Fatalf("admin %s: %d %s", action, response.Code, response.Body.String())
			}
			if _, retained := fixture.handler.upgradeBinaries[action]; retained {
				t.Fatalf("%s retained upgrade binary", action)
			}
			for _, current := range []*http.Client{client, renewedClient} {
				if code, _ := postTest(t, current, server.URL+"/api/agents", []byte(`{"hostname":"host"}`), ""); code != http.StatusUnauthorized {
					t.Fatalf("%s certificate accepted: %d", action, code)
				}
				if code, _ := postTest(t, current, server.URL+"/api/agents/renew", body, ""); code != http.StatusUnauthorized {
					t.Fatalf("%s renewal accepted: %d", action, code)
				}
			}
			var total, revoked int
			if err := fixture.handler.db.QueryRow(`SELECT COUNT(*), COUNT(revoked_at) FROM agent_certificates WHERE agent_id=?`, action).Scan(&total, &revoked); err != nil {
				t.Fatal(err)
			}
			if action == "reject" && (total != 2 || revoked != 2) || action == "delete" && total != 0 {
				t.Fatalf("%s certificates: total=%d revoked=%d", action, total, revoked)
			}
		})
	}
}

func TestRejectRollsBackWhenRevocationFails(t *testing.T) {
	fixture := newSecurityFixture(t)
	issueTestClient(t, fixture, "pending", "pending", time.Hour, true)
	testdb.RejectWrites(t, fixture.handler.db,
		`CREATE TRIGGER fail_revocation BEFORE UPDATE OF revoked_at ON agent_certificates BEGIN SELECT RAISE(ABORT, 'failure'); END`,
		`CREATE TRIGGER fail_revocation BEFORE UPDATE OF revoked_at ON agent_certificates FOR EACH ROW EXECUTE FUNCTION test_reject_write()`)
	admin := http.NewServeMux()
	fixture.handler.Register(admin)
	if response := serve(admin, http.MethodPost, "/api/agents/pending/reject", nil); response.Code != http.StatusInternalServerError {
		t.Fatalf("reject: %d", response.Code)
	}
	var status string
	if err := fixture.handler.db.QueryRow(`SELECT status FROM agents WHERE id='pending'`).Scan(&status); err != nil || status != "pending" {
		t.Fatalf("status after rollback: %q, %v", status, err)
	}
}

func TestRenewalRechecksRevocation(t *testing.T) {
	fixture := newSecurityFixture(t)
	certificate := issueTestClient(t, fixture, "pending", "pending", time.Hour, true)
	admin := http.NewServeMux()
	fixture.handler.Register(admin)
	if response := serve(admin, http.MethodPost, "/api/agents/pending/reject", nil); response.Code != http.StatusOK {
		t.Fatalf("reject: %d", response.Code)
	}
	csr, _ := testCSR(t)
	body, _ := json.Marshal(map[string]string{"csr": csr})
	request := httptest.NewRequest(http.MethodPost, "/api/agents/renew", bytes.NewReader(body))
	request.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{certificate.Leaf}}
	request = request.WithContext(context.WithValue(request.Context(), agentIdentityKey{}, agentIdentity{id: "pending", status: "pending"}))
	response := httptest.NewRecorder()
	fixture.security.renew(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("renewal after rejection: %d %s", response.Code, response.Body.String())
	}
	var count int
	if err := fixture.handler.db.QueryRow(`SELECT COUNT(*) FROM agent_certificates WHERE agent_id='pending'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("certificate count: %d, %v", count, err)
	}
}

func TestAgentRejectsMissingWrongCAAndExpiredCertificates(t *testing.T) {
	fixture := newSecurityFixture(t)
	server := agentServer(t, fixture.security)
	wrong := newSecurityFixture(t)
	foreign := issueTestClient(t, wrong, "foreign", "approved", time.Hour, false)
	expired := issueTestClient(t, fixture, "expired", "approved", time.Nanosecond, true)
	for name, client := range map[string]*http.Client{
		"missing":  server.Client(),
		"wrong CA": clientWithCertificate(server, foreign),
		"expired":  clientWithCertificate(server, expired),
	} {
		response, err := client.Post(server.URL+"/api/agents", "application/json", bytes.NewBufferString(`{"hostname":"host"}`))
		if err == nil {
			response.Body.Close()
			t.Errorf("%s certificate passed TLS: %d", name, response.StatusCode)
		}
	}
}

func TestInstallerDownloadsFromEnrollment(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl is not installed")
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		t.Skip("systemctl is not installed")
	}
	if _, err := os.Stat("/etc/os-release"); err != nil {
		t.Skip("Linux os-release is unavailable")
	}
	if _, firstErr := os.Stat("/lib/systemd/systemd"); firstErr != nil {
		if _, secondErr := os.Stat("/usr/lib/systemd/systemd"); secondErr != nil {
			t.Skip("systemd is unavailable")
		}
	}
	if _, err := os.Lstat("/etc/systemd/system/thetherian-agent.service"); !os.IsNotExist(err) {
		t.Skip("agent service already exists or cannot be checked")
	}

	fixture := newSecurityFixture(t)
	directory := t.TempDir()
	binary := filepath.Join(directory, "agent")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\necho bootstrap-agent-reached\nexit 42\n"), 0700); err != nil {
		t.Fatal(err)
	}
	fixture.handler.agentBinaryPath = binary
	var requests atomic.Int32
	var redirect atomic.Bool
	handler := fixture.security.EnrollmentHandler()
	server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/api/deployment/agent" {
			requests.Add(1)
			if redirect.Load() {
				http.Redirect(response, request, "/redirected", http.StatusFound)
				return
			}
		}
		handler.ServeHTTP(response, request)
	}))
	defer server.Close()
	caFile := filepath.Join(directory, "server-ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	mockBin := filepath.Join(directory, "mock-bin")
	if err := os.Mkdir(mockBin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mockBin, "id"), []byte("#!/bin/sh\nprintf '0\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	environment := append(os.Environ(),
		"PATH="+mockBin+":"+os.Getenv("PATH"),
		"THETHERIAN_SERVER_URL="+server.URL,
		"THETHERIAN_ENROLLMENT_URL="+server.URL,
		"THETHERIAN_DEPLOYMENT_URL=https://incorrect.invalid",
		"THETHERIAN_SERVER_CA_FILE="+caFile,
		"THETHERIAN_CONFIG_DIR="+filepath.Join(directory, "config"),
		"THETHERIAN_STATE_DIR="+filepath.Join(directory, "state"),
		"THETHERIAN_BIN_DIR="+filepath.Join(directory, "bin"),
		"THETHERIAN_UPGRADE_URL=",
		"THETHERIAN_AGENT_SHA256=",
	)
	command := exec.Command("sh", "-c", deploy.InstallScript)
	digest := sha256.Sum256(server.Certificate().RawSubjectPublicKeyInfo)
	environment = append(environment, "THETHERIAN_SERVER_SPKI_PIN=sha256//"+base64.StdEncoding.EncodeToString(digest[:]))
	command.Env = environment
	output, err := command.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 42 || !strings.Contains(string(output), "bootstrap-agent-reached") {
		t.Fatalf("installer did not reach downloaded agent: %v\n%s", err, output)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("enrollment binary requests: got %d, want 1", got)
	}
	command = exec.Command("sh", "-c", deploy.InstallScript)
	command.Env = append(environment, "THETHERIAN_SERVER_SPKI_PIN=sha256//AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	output, err = command.CombinedOutput()
	if err == nil || strings.Contains(string(output), "bootstrap-agent-reached") || requests.Load() != 1 {
		t.Fatalf("installer accepted wrong pin: %v\n%s", err, output)
	}
	redirect.Store(true)
	command = exec.Command("sh", "-c", deploy.InstallScript)
	command.Env = environment
	output, err = command.CombinedOutput()
	if err == nil || !strings.Contains(string(output), "HTTP 302") || strings.Contains(string(output), "bootstrap-agent-reached") {
		t.Fatalf("installer accepted redirect: %v\n%s", err, output)
	}
	redirect.Store(false)
	wrongCA := filepath.Join(directory, "wrong-ca.pem")
	if err := os.WriteFile(wrongCA, fixture.ca.CAPEM(), 0600); err != nil {
		t.Fatal(err)
	}
	command = exec.Command("sh", "-c", deploy.InstallScript)
	command.Env = append(environment, "THETHERIAN_SERVER_CA_FILE="+wrongCA)
	output, err = command.CombinedOutput()
	if err == nil || strings.Contains(string(output), "bootstrap-agent-reached") {
		t.Fatalf("installer accepted untrusted server: %v\n%s", err, output)
	}
}

func TestAgentInstallLinkIsHashedBoundAndRevocable(t *testing.T) {
	t.Setenv("ENROLLMENT_PUBLIC_ORIGIN", "https://enroll.example")
	t.Setenv("AGENT_PUBLIC_ORIGIN", "https://agent.example")
	fixture := newSecurityFixture(t)
	binary := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(binary, []byte("agent-binary"), 0600); err != nil {
		t.Fatal(err)
	}
	fixture.handler.agentBinaryPath = binary
	certificate, err := fixture.ca.IssueServer(nil, []net.IP{net.ParseIP("127.0.0.1")}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.security.SetEnrollmentCertificate(certificate); err != nil {
		t.Fatal(err)
	}
	admin := http.NewServeMux()
	fixture.security.RegisterAdmin(admin)
	created := serve(admin, http.MethodPost, "/api/admin/agent-installs", []byte(`{"ttl_seconds":900,"max_downloads":2}`))
	if created.Code != http.StatusCreated {
		t.Fatalf("create install: %d %s", created.Code, created.Body.String())
	}
	var result struct {
		ID          string `json:"id"`
		Secret      string `json:"secret"`
		InstallPath string `json:"install_path"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Secret) != 43 || len(result.ID) != 32 || result.ID == result.Secret || result.InstallPath != "/installscript-"+result.Secret+".sh" {
		t.Fatalf("invalid install result: %+v", result)
	}
	var storedSecret []byte
	if err := fixture.handler.db.QueryRow(`SELECT secret_hash FROM agent_installs WHERE id = ?`, result.ID).Scan(&storedSecret); err != nil {
		t.Fatal(err)
	}
	if string(storedSecret) == result.Secret {
		t.Fatal("install secret stored in plaintext")
	}
	if listed := serve(admin, http.MethodGet, "/api/admin/agent-installs", nil); listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), result.ID) || strings.Contains(listed.Body.String(), result.Secret) {
		t.Fatalf("list installs: %d %s", listed.Code, listed.Body.String())
	}
	if status := serve(admin, http.MethodGet, "/api/admin/agent-installs/"+result.ID, nil); status.Code != http.StatusOK || strings.Contains(status.Body.String(), result.Secret) {
		t.Fatalf("install status leaks secret: %d %s", status.Code, status.Body.String())
	}
	enrollment := httptest.NewTLSServer(fixture.security.EnrollmentHandler())
	defer enrollment.Close()
	response, err := enrollment.Client().Get(enrollment.URL + "/installscript-" + result.Secret + ".sh")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK || response.Header.Get("Cache-Control") != "no-store" || !strings.Contains(string(body), "sha256sum -c") {
		t.Fatalf("install download: %d headers=%v body=%s", response.StatusCode, response.Header, body)
	}
	if _, err := fixture.handler.db.Exec(`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES ('revocable-agent', 'Revocable agent', 'revocable-host', '', '', 'revocable-agent', 'revocable-fingerprint', 'approved')`); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.handler.db.Exec(`UPDATE agent_installs SET agent_id = 'revocable-agent', enrolled_at = unixepoch() WHERE public_id = ?`, result.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.handler.db.Exec(`INSERT INTO agent_certificates (fingerprint, agent_id, expires_at) VALUES ('revocable-fingerprint', 'revocable-agent', unixepoch() + 3600)`); err != nil {
		t.Fatal(err)
	}
	revoked := serve(admin, http.MethodPost, "/api/admin/agent-installs/"+result.ID+"/revoke", nil)
	if revoked.Code != http.StatusOK {
		t.Fatalf("revoke install: %d %s", revoked.Code, revoked.Body.String())
	}
	status := serve(admin, http.MethodGet, "/api/admin/agent-installs/"+result.ID, nil)
	if status.Code != http.StatusOK || strings.Contains(status.Body.String(), `"status":"revoked"`) {
		t.Fatalf("used install revocation marked the enrolled agent revoked: %d %s", status.Code, status.Body)
	}
	var installStatus string
	if err := fixture.handler.db.QueryRow(`SELECT status FROM agent_installs WHERE public_id = ?`, result.ID).Scan(&installStatus); err != nil || installStatus != "revoked" {
		t.Fatalf("install link was not revoked: status=%q err=%v", installStatus, err)
	}
	var revokedAt sql.NullInt64
	if err := fixture.handler.db.QueryRow(`SELECT revoked_at FROM agent_certificates WHERE fingerprint = 'revocable-fingerprint'`).Scan(&revokedAt); err != nil {
		t.Fatalf("read agent certificate: revoked_at=%v err=%v", revokedAt, err)
	}
	if revokedAt.Valid {
		t.Fatal("revoking an installation link revoked the enrolled agent certificate")
	}
	agentsResponse := httptest.NewRecorder()
	fixture.handler.listAgents(agentsResponse, httptest.NewRequest(http.MethodGet, "/api/agents", nil))
	var agents []agent
	if err := json.Unmarshal(agentsResponse.Body.Bytes(), &agents); err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 || agents[0].Status == "revoked" {
		t.Fatalf("installation revocation revoked the enrolled agent: %+v", agents)
	}
	response, err = enrollment.Client().Get(enrollment.URL + "/installscript-" + result.Secret + ".sh")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusGone {
		t.Fatalf("revoked install status: %d", response.StatusCode)
	}
	var usedAt sql.NullInt64
	if err := fixture.handler.db.QueryRow(`SELECT used_at FROM enrollment_tokens WHERE token_hash = (SELECT token_hash FROM agent_installs WHERE id = ?)`, result.ID).Scan(&usedAt); err != nil {
		t.Fatal(err)
	}
	if !usedAt.Valid {
		t.Fatal("revocation did not invalidate enrollment token")
	}
}

func TestRevokedAgentsAreNotTaskTargets(t *testing.T) {
	fixture := newSecurityFixture(t)
	for _, agent := range []struct {
		id     string
		status string
	}{
		{id: "approved-agent", status: "approved"},
		{id: "revoked-agent", status: "approved"},
	} {
		if _, err := fixture.handler.db.Exec(`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES (?, ?, ?, '', '', ?, ?, ?)`, agent.id, agent.id, agent.id, agent.id, agent.id+"-fingerprint", agent.status); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := fixture.handler.db.Exec(`INSERT INTO agent_certificates (fingerprint, agent_id, expires_at, revoked_at) VALUES ('revoked-agent-fingerprint', 'revoked-agent', unixepoch() + 3600, unixepoch())`); err != nil {
		t.Fatal(err)
	}
	if fixture.handler.targetExists(context.Background(), "agent", "revoked-agent") {
		t.Fatal("revoked agent must not be a task target")
	}
	if !fixture.handler.targetExists(context.Background(), "agent", "approved-agent") {
		t.Fatal("approved agent should remain a task target")
	}
	upgradeResponse := httptest.NewRecorder()
	fixture.handler.createUpgrade(upgradeResponse, httptest.NewRequest(http.MethodPost, "/api/upgrades", nil))
	if upgradeResponse.Code != http.StatusCreated {
		t.Fatalf("create upgrade: %d %s", upgradeResponse.Code, upgradeResponse.Body.String())
	}
	var upgrade struct {
		ID    string `json:"id"`
		Total int    `json:"total"`
	}
	if err := json.Unmarshal(upgradeResponse.Body.Bytes(), &upgrade); err != nil {
		t.Fatal(err)
	}
	if upgrade.Total != 1 {
		t.Fatalf("upgrade should target only the approved agent: total=%d", upgrade.Total)
	}
	var upgradeAgentID string
	if err := fixture.handler.db.QueryRow(`SELECT agent_id FROM upgrade_agents WHERE upgrade_id = ?`, upgrade.ID).Scan(&upgradeAgentID); err != nil || upgradeAgentID != "approved-agent" {
		t.Fatalf("revoked agent entered upgrade: agent=%q err=%v", upgradeAgentID, err)
	}
}

func TestCreateTaskRunsSkipsRevokedGroupMembers(t *testing.T) {
	fixture := newSecurityFixture(t)
	for _, statement := range []string{
		`INSERT INTO groups (id, name) VALUES ('test-group', 'Test group')`,
		`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES ('approved-agent', 'Approved', 'approved-host', '', '', 'approved-agent', 'approved-fingerprint', 'approved')`,
		`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES ('revoked-agent', 'Revoked', 'revoked-host', '', '', 'revoked-agent', 'revoked-fingerprint', 'approved')`,
		`INSERT INTO agent_certificates (fingerprint, agent_id, expires_at, revoked_at) VALUES ('revoked-fingerprint', 'revoked-agent', unixepoch() + 3600, unixepoch())`,
		`INSERT INTO agent_groups (agent_id, group_id) VALUES ('approved-agent', 'test-group')`,
		`INSERT INTO agent_groups (agent_id, group_id) VALUES ('revoked-agent', 'test-group')`,
		`INSERT INTO plays (id, name, source_type, content_yaml, content_sha256) VALUES ('test-play', 'test-play', 'local', '', '')`,
		`INSERT INTO tasks (id, play_id, status, target_type, target_id, created_by) VALUES ('test-task', 'test-play', 'queued', 'group', 'test-group', 'test')`,
	} {
		if _, err := fixture.handler.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := fixture.handler.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.handler.createTaskRuns(tx, "test-task", "group", "test-group", nil); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var count int
	var agentID string
	if err := fixture.handler.db.QueryRow(`SELECT COUNT(*), MIN(agent_id) FROM task_runs WHERE task_id = 'test-task'`).Scan(&count, &agentID); err != nil {
		t.Fatal(err)
	}
	if count != 1 || agentID != "approved-agent" {
		t.Fatalf("group task should include only the approved agent: count=%d agent=%q", count, agentID)
	}
}

func TestTaskResultErrorsAreRedactedDuringAndAfterReboot(t *testing.T) {
	fixture := newSecurityFixture(t)
	certificate := issueTestClient(t, fixture, "approved", "approved", time.Hour, true)
	server := agentServer(t, fixture.security)
	client := clientWithCertificate(server, certificate)
	for _, statement := range []string{
		`INSERT INTO plays (id,name,source_type,content_yaml,content_sha256) VALUES ('play','play','local','test','hash')`,
		`INSERT INTO tasks (id,play_id,status,target_type,target_id,created_by) VALUES ('task','play','running','agent','approved','admin')`,
		`INSERT INTO task_runs (id,task_id,agent_id,status,started_at) VALUES ('run','task','approved','running',unixepoch())`,
		`INSERT INTO agent_operations (id,agent_id,kind,task_run_id,status,sequence_no) VALUES ('op','approved','task','run','grace',1)`,
	} {
		if _, err := fixture.handler.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}

	if code, body := postTest(t, client, server.URL+"/api/tasks/task/result", []byte(`{"run_id":"run","success":false,"error":"token: pending-secret"}`), ""); code != http.StatusAccepted {
		t.Fatalf("pending task result: %d %s", code, body)
	}
	var resultJSON string
	if err := fixture.handler.db.QueryRow(`SELECT result_json FROM task_runs WHERE id = 'run'`).Scan(&resultJSON); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(resultJSON, "pending-secret") {
		t.Fatalf("pending task result leaked a credential: %s", resultJSON)
	}

	if code, body := postTest(t, client, server.URL+"/api/tasks/task/reboot/result", []byte(`{"run_id":"run","success":false,"error":"Authorization: Bearer reboot-secret"}`), ""); code != http.StatusOK {
		t.Fatalf("reboot result: %d %s", code, body)
	}
	if err := fixture.handler.db.QueryRow(`SELECT result_json FROM task_runs WHERE id = 'run'`).Scan(&resultJSON); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(resultJSON, "reboot-secret") {
		t.Fatalf("reboot result leaked a credential: %s", resultJSON)
	}
}

func TestInstallerWithRealAgentEnrollment(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl is not installed")
	}
	if _, err := os.Stat("/lib/systemd/systemd"); err != nil {
		if _, err := os.Stat("/usr/lib/systemd/systemd"); err != nil {
			t.Skip("systemd is unavailable")
		}
	}
	fixture := newSecurityFixture(t)
	directory := t.TempDir()
	binary := filepath.Join(directory, "source-agent")
	build := exec.Command("go", "build", "-o", binary, "../../../cmd/agent")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build agent: %v\n%s", err, output)
	}
	fixture.handler.agentBinaryPath = binary
	certificate, err := fixture.ca.IssueServer(nil, []net.IP{net.ParseIP("127.0.0.1")}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(fixture.security.EnrollmentHandler())
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{certificate}}
	server.StartTLS()
	defer server.Close()
	digest := sha256.Sum256(certificate.Leaf.RawSubjectPublicKeyInfo)
	pin := "sha256//" + base64.StdEncoding.EncodeToString(digest[:])
	caFile := filepath.Join(directory, "downloaded-ca.pem")
	download := exec.Command("curl", "--disable", "--silent", "--show-error", "--proto", "=https", "--noproxy", "*", "--insecure", "--pinnedpubkey", pin, "--output", caFile, server.URL+"/api/enrollment/ca")
	if output, err := download.CombinedOutput(); err != nil {
		t.Fatalf("download CA: %v\n%s", err, output)
	}
	token := createTestToken(t, fixture.security)
	mock := filepath.Join(directory, "mock")
	systemdDir := filepath.Join(directory, "systemd")
	for _, dir := range []string{mock, systemdDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for name, script := range map[string]string{"id": "#!/bin/sh\necho 0\n", "systemctl": "#!/bin/sh\nexit 0\n"} {
		if err := os.WriteFile(filepath.Join(mock, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	command := exec.Command("sh", "-c", deploy.InstallScript)
	command.Stdin = strings.NewReader(token + "\n")
	command.Env = append(os.Environ(), "PATH="+mock+":"+os.Getenv("PATH"), "THETHERIAN_SERVER_URL="+server.URL, "THETHERIAN_ENROLLMENT_URL="+server.URL, "THETHERIAN_SERVER_CA_FILE="+caFile, "THETHERIAN_SERVER_SPKI_PIN="+pin, "THETHERIAN_CONFIG_DIR="+filepath.Join(directory, "config"), "THETHERIAN_STATE_DIR="+filepath.Join(directory, "state"), "THETHERIAN_BIN_DIR="+filepath.Join(directory, "bin"), "THETHERIAN_SYSTEMD_DIR="+systemdDir, "THETHERIAN_UPGRADE_URL=")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("install agent: %v\n%s", err, output)
	}
	installedCA, err := os.ReadFile(filepath.Join(directory, "config", "server-ca.pem"))
	if err != nil || !bytes.Equal(installedCA, fixture.ca.CAPEM()) {
		t.Fatalf("installed CA: %v", err)
	}
	if _, err := os.Stat(filepath.Join(directory, "state", "identity.json")); err != nil {
		t.Fatalf("agent identity: %v", err)
	}
	if _, err := os.Stat(filepath.Join(systemdDir, "thetherian-agent.service")); err != nil {
		t.Fatalf("agent service: %v", err)
	}
	var status string
	if err := fixture.handler.db.QueryRow(`SELECT status FROM agents`).Scan(&status); err != nil || status != "pending" {
		t.Fatalf("agent status: %q, %v", status, err)
	}
	csr, _ := testCSR(t)
	body, _ := json.Marshal(enrollmentInput{CSR: csr, Hostname: "replay"})
	if code, _ := postTest(t, server.Client(), server.URL+"/api/enrollment", body, token); code != http.StatusUnauthorized {
		t.Fatalf("token replay status: %d", code)
	}
}

func TestAgentDownloadsAndUpgradeClaim(t *testing.T) {
	t.Setenv("AGENT_CONNECTION_ADDR", ":44323")
	fixture := newSecurityFixture(t)
	path := filepath.Join(t.TempDir(), "agent")
	original := []byte("original binary")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	fixture.handler.agentBinaryPath = path
	if _, err := fixture.handler.db.Exec(`UPDATE settings SET value='trusted.example' WHERE key='server_address'`); err != nil {
		t.Fatal(err)
	}
	approved := issueTestClient(t, fixture, "approved", "approved", time.Hour, true)
	pending := issueTestClient(t, fixture, "pending", "pending", time.Hour, true)
	agent := agentServer(t, fixture.security)
	client := clientWithCertificate(agent, approved)
	pendingClient := clientWithCertificate(agent, pending)
	if response, err := agent.Client().Get(agent.URL + "/api/deployment/agent"); err == nil {
		response.Body.Close()
		t.Fatalf("download without certificate: %d", response.StatusCode)
	}
	enrollment := httptest.NewTLSServer(fixture.security.EnrollmentHandler())
	defer enrollment.Close()
	get := func(client *http.Client, target string) (int, []byte) {
		t.Helper()
		response, err := client.Get(target)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, data
	}
	if code, data := get(enrollment.Client(), enrollment.URL+"/api/deployment/agent"); code != http.StatusOK || !bytes.Equal(data, original) {
		t.Fatalf("bootstrap: %d %q", code, data)
	}
	if code, data := get(enrollment.Client(), enrollment.URL+"/api/deployment/install.sh"); code != http.StatusOK || string(data) != deploy.InstallScript {
		t.Fatalf("enrollment installer: %d", code)
	}
	if result := serve(fixture.security.EnrollmentHandler().(*http.ServeMux), "GET", "/api/deployment/agent", nil); result.Code != http.StatusForbidden {
		t.Fatalf("plaintext bootstrap: %d", result.Code)
	}
	if result := serve(fixture.security.EnrollmentHandler().(*http.ServeMux), "GET", "/api/deployment/install.sh", nil); result.Code != http.StatusForbidden {
		t.Fatalf("plaintext installer: %d", result.Code)
	}
	incompleteTLS := httptest.NewRequest(http.MethodGet, "/api/deployment/install.sh", nil)
	incompleteTLS.TLS = &tls.ConnectionState{}
	incompleteResponse := httptest.NewRecorder()
	fixture.security.EnrollmentHandler().ServeHTTP(incompleteResponse, incompleteTLS)
	if incompleteResponse.Code != http.StatusForbidden {
		t.Fatalf("incomplete TLS installer: %d", incompleteResponse.Code)
	}
	if code, _ := get(enrollment.Client(), enrollment.URL+"/api/admin/agent-ca"); code != http.StatusNotFound {
		t.Fatalf("bootstrap admin route: %d", code)
	}
	admin := http.NewServeMux()
	fixture.handler.Register(admin)
	if result := serve(admin, "GET", "/api/deployment/install.sh", nil); result.Code != http.StatusOK || result.Body.String() != deploy.InstallScript {
		t.Fatalf("installer download: %d", result.Code)
	}
	if code, _ := get(pendingClient, agent.URL+"/api/deployment/agent"); code != http.StatusForbidden {
		t.Fatalf("pending download: %d", code)
	}
	if code, data := get(client, agent.URL+"/api/deployment/agent"); code != http.StatusOK || !bytes.Equal(data, original) {
		t.Fatalf("approved download: %d %q", code, data)
	}
	for _, statement := range []string{
		`INSERT INTO upgrades (id,status) VALUES ('upgrade','queued')`,
		`INSERT INTO upgrade_agents (id,upgrade_id,agent_id,status) VALUES ('ua','upgrade','approved','queued')`,
		`INSERT INTO agent_operations (id,agent_id,kind,upgrade_agent_id,status,sequence_no) VALUES ('op','approved','upgrade','ua','queued',1)`,
	} {
		if _, err := fixture.handler.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	request, err := http.NewRequest(http.MethodPost, agent.URL+"/api/agents", bytes.NewBufferString(`{"hostname":"host"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Host = "attacker.example"
	request.Header.Set("X-Forwarded-Host", "attacker.example")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	var heartbeat struct {
		Upgrade *upgradeCommand `json:"upgrade"`
	}
	if err := json.NewDecoder(response.Body).Decode(&heartbeat); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	digest := sha256.Sum256(original)
	if heartbeat.Upgrade == nil || heartbeat.Upgrade.ID != "upgrade" || heartbeat.Upgrade.ServerURL != "https://trusted.example:44323" || heartbeat.Upgrade.SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatalf("upgrade claim: %+v", heartbeat.Upgrade)
	}
	if err := os.WriteFile(path, []byte("replacement binary"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, data := get(client, agent.URL+"/api/deployment/agent"); code != http.StatusOK || !bytes.Equal(data, original) {
		t.Fatalf("pinned upgrade download: %d %q", code, data)
	}
	if code, data := get(enrollment.Client(), enrollment.URL+"/api/deployment/agent"); code != http.StatusOK || string(data) != "replacement binary" {
		t.Fatalf("new bootstrap download: %d %q", code, data)
	}
	if code, _ := postTest(t, client, agent.URL+"/api/upgrades/upgrade/agents/approved/result", []byte(`{"success":true}`), ""); code != http.StatusOK {
		t.Fatalf("upgrade result: %d", code)
	}
	fixture.handler.upgradeMu.Lock()
	_, retained := fixture.handler.upgradeBinaries["approved"]
	fixture.handler.upgradeMu.Unlock()
	if retained {
		t.Fatal("finished upgrade retained binary")
	}
	if _, err := fixture.handler.db.Exec(`UPDATE agent_operations SET status='running' WHERE id='op'`); err != nil {
		t.Fatal(err)
	}
	if code, _ := get(client, agent.URL+"/api/deployment/agent"); code != http.StatusServiceUnavailable {
		t.Fatalf("missing pinned binary: %d", code)
	}
}

func TestUpgradeClaimFailsClosed(t *testing.T) {
	fixture := newSecurityFixture(t)
	issueTestClient(t, fixture, "approved", "approved", time.Hour, true)
	for _, statement := range []string{
		`INSERT INTO upgrades (id,status) VALUES ('upgrade','queued')`,
		`INSERT INTO upgrade_agents (id,upgrade_id,agent_id,status) VALUES ('ua','upgrade','approved','queued')`,
		`INSERT INTO agent_operations (id,agent_id,kind,upgrade_agent_id,status,sequence_no) VALUES ('op','approved','upgrade','ua','queued',1)`,
	} {
		if _, err := fixture.handler.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "agent")
	fixture.handler.agentBinaryPath = path
	for _, origin := range []string{"", "http://example.test", "https://user@example.test", "https://example.test/path", "https://example.test?query"} {
		fixture.handler.upgradeOrigin = origin
		if command := fixture.handler.claimUpgrade("approved"); command != nil {
			t.Fatalf("accepted origin %q: %+v", origin, command)
		}
	}
	fixture.handler.upgradeOrigin = "https://example.test:44323"
	if command := fixture.handler.claimUpgrade("approved"); command != nil {
		t.Fatalf("accepted missing binary: %+v", command)
	}
	var status string
	if err := fixture.handler.db.QueryRow(`SELECT status FROM agent_operations WHERE id='op'`).Scan(&status); err != nil || status != "queued" {
		t.Fatalf("failed claim changed status: %q, %v", status, err)
	}
}

func TestUpgradeVerificationFailureStatus(t *testing.T) {
	fixture := newSecurityFixture(t)
	certificate := issueTestClient(t, fixture, "approved", "approved", time.Hour, true)
	server := agentServer(t, fixture.security)
	client := clientWithCertificate(server, certificate)
	for _, statement := range []string{
		`INSERT INTO upgrades (id,status) VALUES ('upgrade','running')`,
		`INSERT INTO upgrade_agents (id,upgrade_id,agent_id,status) VALUES ('ua','upgrade','approved','running')`,
		`INSERT INTO agent_operations (id,agent_id,kind,upgrade_agent_id,status,sequence_no) VALUES ('op','approved','upgrade','ua','running',1)`,
	} {
		if _, err := fixture.handler.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	fixture.handler.upgradeBinaries = map[string][]byte{"approved": []byte("binary")}
	if code, data := postTest(t, client, server.URL+"/api/upgrades/upgrade/agents/approved/result", []byte(`{"success":false,"error":"upgrade SHA-256 digest mismatch"}`), ""); code != http.StatusOK {
		t.Fatalf("report: %d %s", code, data)
	}
	var upgradeStatus, agentStatus, operationStatus, errorText string
	if err := fixture.handler.db.QueryRow(`SELECT u.status, ua.status, op.status, ua.error FROM upgrades u JOIN upgrade_agents ua ON ua.upgrade_id=u.id JOIN agent_operations op ON op.upgrade_agent_id=ua.id WHERE u.id='upgrade'`).Scan(&upgradeStatus, &agentStatus, &operationStatus, &errorText); err != nil || upgradeStatus != "error" || agentStatus != "error" || operationStatus != "failed" || !strings.Contains(errorText, "digest mismatch") {
		t.Fatalf("upgrade failure: %q %q %q %q %v", upgradeStatus, agentStatus, operationStatus, errorText, err)
	}
	admin := http.NewServeMux()
	fixture.handler.Register(admin)
	response := serve(admin, http.MethodGet, "/api/upgrades/current", nil)
	var status struct {
		Status     string `json:"status"`
		ErrorCount int    `json:"error_count"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &status); response.Code != http.StatusOK || err != nil || status.Status != "error" || status.ErrorCount != 1 {
		t.Fatalf("current status: %d %s (%v)", response.Code, response.Body.String(), err)
	}
	if _, retained := fixture.handler.upgradeBinaries["approved"]; retained {
		t.Fatal("failed upgrade retained binary")
	}
}

func TestUpgradeOriginUsesLiveServerSettings(t *testing.T) {
	t.Setenv("AGENT_CONNECTION_ADDR", "127.0.0.1:45443")
	fixture := newSecurityFixture(t)
	fixture.handler.serverAddress = "127.0.0.1"
	issueTestClient(t, fixture, "approved", "approved", time.Hour, true)
	path := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(path, []byte("binary"), 0600); err != nil {
		t.Fatal(err)
	}
	fixture.handler.agentBinaryPath = path
	for _, statement := range []string{
		`INSERT INTO upgrades (id,status) VALUES ('upgrade','queued')`,
		`INSERT INTO upgrade_agents (id,upgrade_id,agent_id,status) VALUES ('ua','upgrade','approved','queued')`,
		`INSERT INTO agent_operations (id,agent_id,kind,upgrade_agent_id,status,sequence_no) VALUES ('op','approved','upgrade','ua','queued',1)`,
	} {
		if _, err := fixture.handler.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	for _, address := range []string{"first.example", "second.example"} {
		if _, err := fixture.handler.db.Exec(`UPDATE settings SET value=? WHERE key='server_address'`, address); err != nil {
			t.Fatal(err)
		}
		command := fixture.handler.claimUpgrade("approved")
		if command == nil || command.ServerURL != "https://"+address+":45443" {
			t.Fatalf("origin for %q: %+v", address, command)
		}
		for _, statement := range []string{`UPDATE agent_operations SET status='queued' WHERE id='op'`, `UPDATE upgrade_agents SET status='queued' WHERE id='ua'`} {
			if _, err := fixture.handler.db.Exec(statement); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := fixture.handler.db.Exec(`UPDATE settings SET value='bad.example/path' WHERE key='server_address'`); err != nil {
		t.Fatal(err)
	}
	if command := fixture.handler.claimUpgrade("approved"); command != nil {
		t.Fatalf("accepted invalid setting: %+v", command)
	}
	if _, err := fixture.handler.db.Exec(`UPDATE settings SET value='valid.example' WHERE key='server_address'`); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_CONNECTION_ADDR", "invalid")
	if command := fixture.handler.claimUpgrade("approved"); command != nil {
		t.Fatalf("accepted invalid listener: %+v", command)
	}
	t.Setenv("AGENT_PUBLIC_ORIGIN", "https://public.example:443")
	command := fixture.handler.claimUpgrade("approved")
	if command == nil || command.ServerURL != "https://public.example:443" {
		t.Fatalf("public origin: %+v", command)
	}
	for _, statement := range []string{`UPDATE agent_operations SET status='queued' WHERE id='op'`, `UPDATE upgrade_agents SET status='queued' WHERE id='ua'`} {
		if _, err := fixture.handler.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AGENT_PUBLIC_ORIGIN", "http://public.example")
	if command := fixture.handler.claimUpgrade("approved"); command != nil {
		t.Fatalf("accepted invalid public origin: %+v", command)
	}
}
