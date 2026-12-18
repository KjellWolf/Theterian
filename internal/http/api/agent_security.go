package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"thetherian/internal/notification"
	"thetherian/internal/pki"
)

const agentCertificateValidity = 24 * time.Hour

type agentIdentityKey struct{}
type agentIdentity struct{ id, status, fingerprint string }

// AgentSecurity exposes separate administrative, enrollment and mTLS agent routes.
type AgentSecurity struct {
	handler   *Handler
	ca        *pki.Authority
	roots     *x509.CertPool
	serverPin string
}

func (security *AgentSecurity) SetEnrollmentCertificate(certificate tls.Certificate) error {
	if len(certificate.Certificate) == 0 {
		return errors.New("missing enrollment server certificate")
	}
	leaf, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil {
		return err
	}
	digest := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	security.serverPin = "sha256//" + base64.StdEncoding.EncodeToString(digest[:])
	security.handler.enrollmentPin = security.serverPin
	return nil
}

// NewAgentSecurity requires migration 018 and an initialized, trusted CA.
func NewAgentSecurity(handler *Handler, ca *pki.Authority) (*AgentSecurity, error) {
	if handler == nil || handler.db == nil || ca == nil {
		return nil, errors.New("agent security requires a database and CA")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca.CAPEM()) {
		return nil, errors.New("invalid agent CA")
	}
	handler.enrollmentCA = append([]byte(nil), ca.CAPEM()...)
	return &AgentSecurity{handler: handler, ca: ca, roots: roots}, nil
}

// AgentTLSConfig supplies client verification settings; the caller must add a server certificate.
func (security *AgentSecurity) AgentTLSConfig() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: security.roots.Clone()}
}

// RegisterAdmin registers routes that the caller must protect with administrator authentication and HTTPS.
func (security *AgentSecurity) RegisterAdmin(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/admin/enrollment-tokens", security.createToken)
	mux.HandleFunc("POST /api/admin/agent-installs", security.createInstall)
	mux.HandleFunc("GET /api/admin/agent-installs", security.listInstalls)
	mux.HandleFunc("GET /api/admin/agent-installs/{id}", security.getInstallStatus)
	mux.HandleFunc("POST /api/admin/agent-installs/{id}/revoke", security.revokeInstall)
	mux.HandleFunc("GET /api/admin/agent-ca", security.getCA)
}

// EnrollmentHandler must be served directly over HTTPS, without requiring a client certificate.
func (security *AgentSecurity) EnrollmentHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /installs/", security.installScript)
	mux.Handle("/", http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || !strings.HasPrefix(request.URL.Path, "/installscript-") {
			http.NotFound(response, request)
			return
		}
		security.installScript(response, request)
	}))
	mux.HandleFunc("POST /api/enrollment", security.enroll)
	mux.HandleFunc("GET /api/enrollment/ca", func(response http.ResponseWriter, request *http.Request) {
		if request.TLS == nil || !request.TLS.HandshakeComplete {
			http.Error(response, "HTTPS required", http.StatusForbidden)
			return
		}
		response.Header().Set("Cache-Control", "no-store")
		security.getCA(response, request)
	})
	mux.HandleFunc("GET /api/deployment/install.sh", func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Cache-Control", "no-store")
		response.Header().Set("Referrer-Policy", "no-referrer")
		if request.TLS == nil || !request.TLS.HandshakeComplete {
			http.Error(response, "HTTPS required", http.StatusForbidden)
			return
		}
		security.handler.downloadInstallScript(response, request)
	})
	mux.HandleFunc("GET /api/deployment/agent", func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Cache-Control", "no-store")
		response.Header().Set("Referrer-Policy", "no-referrer")
		if request.TLS == nil || !request.TLS.HandshakeComplete {
			http.Error(response, "HTTPS required", http.StatusForbidden)
			return
		}
		security.handler.downloadAgentBinary(response, request)
	})
	return mux
}

func (security *AgentSecurity) installScript(response http.ResponseWriter, request *http.Request) {
	if request.TLS == nil || !request.TLS.HandshakeComplete {
		http.Error(response, "HTTPS required", http.StatusForbidden)
		return
	}
	secret := strings.TrimPrefix(request.URL.Path, "/installs/")
	if secret == request.URL.Path {
		secret = strings.TrimPrefix(request.URL.Path, "/installscript-")
	}
	secret = strings.TrimSuffix(secret, ".sh")
	security.handler.installScript(response, request, secret)
}

// AgentHandler is a restricted handler for an HTTPS listener requiring client certificates.
func (security *AgentSecurity) AgentHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/agents", security.handler.createAgent)
	mux.HandleFunc("GET /api/agents/self", func(response http.ResponseWriter, request *http.Request) {
		identity := request.Context().Value(agentIdentityKey{}).(agentIdentity)
		jsonResponse(response, http.StatusOK, map[string]string{"id": identity.id, "status": identity.status})
	})
	mux.HandleFunc("GET /api/deployment/agent", security.handler.downloadAgentBinary)
	mux.Handle("POST /api/tasks/{id}/logs", security.ownedRun(false, http.HandlerFunc(security.handler.appendTaskLog)))
	mux.Handle("POST /api/tasks/{id}/result", security.ownedRun(false, http.HandlerFunc(security.handler.finishTask)))
	mux.Handle("POST /api/tasks/{id}/reboot", security.ownedRun(false, http.HandlerFunc(security.handler.startReboot)))
	mux.Handle("POST /api/tasks/{id}/reboot/cancel", security.ownedRun(true, http.HandlerFunc(security.handler.cancelReboot)))
	mux.Handle("POST /api/tasks/{id}/reboot/result", security.ownedRun(true, http.HandlerFunc(security.handler.finishReboot)))
	mux.Handle("POST /api/upgrades/{upgradeID}/agents/{agentID}/result", security.ownedUpgrade(http.HandlerFunc(security.handler.finishUpgrade)))
	mux.HandleFunc("POST /api/agents/renew", security.renew)
	return security.authenticate(mux)
}

func fingerprint(der []byte) string {
	digest := sha256.Sum256(der)
	return hex.EncodeToString(digest[:])
}

func (security *AgentSecurity) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.TLS == nil || !request.TLS.HandshakeComplete || len(request.TLS.PeerCertificates) == 0 {
			http.Error(response, "client certificate required", http.StatusUnauthorized)
			return
		}
		certificate := request.TLS.PeerCertificates[0]
		intermediates := x509.NewCertPool()
		for _, intermediate := range request.TLS.PeerCertificates[1:] {
			intermediates.AddCert(intermediate)
		}
		if _, err := certificate.Verify(x509.VerifyOptions{Roots: security.roots, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
			http.Error(response, "invalid client certificate", http.StatusUnauthorized)
			return
		}
		var identity agentIdentity
		err := security.handler.db.QueryRowContext(request.Context(), `SELECT a.id, a.status FROM agent_certificates c JOIN agents a ON a.id = c.agent_id WHERE c.fingerprint = ? AND c.revoked_at IS NULL AND c.expires_at > unixepoch() AND a.status IN ('pending', 'approved')`, fingerprint(certificate.Raw)).Scan(&identity.id, &identity.status)
		if err != nil || certificate.Subject.CommonName != identity.id {
			http.Error(response, "client certificate not authorized", http.StatusUnauthorized)
			return
		}
		if identity.status == "pending" && !(request.Method == http.MethodPost && (request.URL.Path == "/api/agents" || request.URL.Path == "/api/agents/renew")) {
			http.Error(response, "agent approval required", http.StatusForbidden)
			return
		}
		identity.fingerprint = fingerprint(certificate.Raw)
		request.Body = http.MaxBytesReader(response, request.Body, 1<<20)
		next.ServeHTTP(response, request.WithContext(context.WithValue(request.Context(), agentIdentityKey{}, identity)))
	})
}

func (security *AgentSecurity) ownedRun(reboot bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(response, request.Body, 1<<20))
		var input struct {
			RunID string `json:"run_id"`
		}
		if err != nil || json.Unmarshal(body, &input) != nil || input.RunID == "" {
			http.Error(response, "invalid run_id", http.StatusBadRequest)
			return
		}
		identity := request.Context().Value(agentIdentityKey{}).(agentIdentity)
		var exists int
		err = security.handler.db.QueryRowContext(request.Context(), `SELECT 1 FROM task_runs r JOIN agent_operations op ON op.task_run_id = r.id AND op.agent_id = r.agent_id WHERE r.id = ? AND r.task_id = ? AND r.agent_id = ? AND op.kind = 'task' AND op.status IN ('running', 'grace') AND (? = 0 OR op.status = 'grace')`, input.RunID, request.PathValue("id"), identity.id, boolInt(reboot)).Scan(&exists)
		if err != nil {
			http.Error(response, "run not authorized", http.StatusForbidden)
			return
		}
		request.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(response, request)
	})
}

func (security *AgentSecurity) ownedUpgrade(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		identity := request.Context().Value(agentIdentityKey{}).(agentIdentity)
		var exists int
		err := security.handler.db.QueryRowContext(request.Context(), `SELECT 1 FROM upgrade_agents ua JOIN agent_operations op ON op.upgrade_agent_id = ua.id AND op.agent_id = ua.agent_id WHERE ua.upgrade_id = ? AND ua.agent_id = ? AND op.kind = 'upgrade' AND op.status IN ('running', 'grace')`, request.PathValue("upgradeID"), identity.id).Scan(&exists)
		if request.PathValue("agentID") != identity.id || err != nil {
			http.Error(response, "upgrade not authorized", http.StatusForbidden)
			return
		}
		request.Body = http.MaxBytesReader(response, request.Body, 1<<20)
		next.ServeHTTP(response, request)
	})
}

func (security *AgentSecurity) createToken(response http.ResponseWriter, request *http.Request) {
	var input struct {
		TTLSeconds int64 `json:"ttl_seconds"`
	}
	request.Body = http.MaxBytesReader(response, request.Body, 4096)
	if !decode(request, &input) || input.TTLSeconds < 1 || input.TTLSeconds > 86400 {
		http.Error(response, "ttl_seconds must be between 1 and 86400", http.StatusBadRequest)
		return
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		serverError(response, err)
		return
	}
	token := base64.RawURLEncoding.EncodeToString(secret)
	hash := sha256.Sum256(secret)
	expires := time.Now().Unix() + input.TTLSeconds
	if _, err := security.handler.db.ExecContext(request.Context(), `INSERT INTO enrollment_tokens (token_hash, expires_at) VALUES (?, ?)`, hash[:], expires); err != nil {
		serverError(response, err)
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	jsonResponse(response, http.StatusCreated, map[string]any{"token": token, "expires_at": expires, "server_pin": security.serverPin})
}

func (security *AgentSecurity) createInstall(response http.ResponseWriter, request *http.Request) {
	var input struct {
		TTLSeconds   int64    `json:"ttl_seconds"`
		MaxDownloads int64    `json:"max_downloads"`
		GroupIDs     []string `json:"group_ids"`
		Tags         []string `json:"tags"`
	}
	request.Body = http.MaxBytesReader(response, request.Body, 4096)
	if !decode(request, &input) || input.TTLSeconds < 1 || input.TTLSeconds > 86400 {
		http.Error(response, "ttl_seconds must be between 1 and 86400", http.StatusBadRequest)
		return
	}
	if input.MaxDownloads == 0 {
		input.MaxDownloads = 1
	}
	if input.MaxDownloads < 1 || input.MaxDownloads > 3 {
		http.Error(response, "max_downloads must be between 1 and 3", http.StatusBadRequest)
		return
	}
	secretBytes := make([]byte, 32)
	if _, err := rand.Read(secretBytes); err != nil {
		serverError(response, err)
		return
	}
	publicIDBytes := make([]byte, 16)
	if _, err := rand.Read(publicIDBytes); err != nil {
		serverError(response, err)
		return
	}
	secret := base64.RawURLEncoding.EncodeToString(secretBytes)
	secretHash := sha256.Sum256(secretBytes)
	id := hex.EncodeToString(publicIDBytes)
	expires := time.Now().Unix() + input.TTLSeconds
	groupIDs, tags, err := normalizeOnboardingTargets(input.GroupIDs, input.Tags)
	if err != nil {
		http.Error(response, err.Error(), http.StatusBadRequest)
		return
	}
	groupJSON, _ := json.Marshal(groupIDs)
	tagsJSON, _ := json.Marshal(tags)
	tx, err := security.handler.db.BeginTx(request.Context(), nil)
	if err == nil {
		_, err = tx.ExecContext(request.Context(), `INSERT INTO enrollment_tokens (token_hash, expires_at) VALUES (?, ?)`, secretHash[:], expires)
	}
	if err == nil {
		if len(groupIDs) > 0 {
			placeholders := strings.TrimRight(strings.Repeat("?,", len(groupIDs)), ",")
			args := make([]any, len(groupIDs))
			for index, groupID := range groupIDs {
				args[index] = groupID
			}
			var count int
			err = tx.QueryRowContext(request.Context(), `SELECT COUNT(*) FROM groups WHERE id IN (`+placeholders+`)`, args...).Scan(&count)
			if err == nil && count != len(groupIDs) {
				err = errors.New("one or more groups do not exist")
			}
		}
	}
	if err == nil {
		_, err = tx.ExecContext(request.Context(), `INSERT INTO agent_installs (id, secret_hash, token_hash, expires_at, max_downloads, target_group_ids_json, target_tags_json, public_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, secretHash[:], secretHash[:], expires, input.MaxDownloads, string(groupJSON), string(tagsJSON), id)
	}
	if err == nil {
		err = tx.Commit()
	} else if tx != nil {
		_ = tx.Rollback()
	}
	if err != nil {
		serverError(response, err)
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	jsonResponse(response, http.StatusCreated, map[string]any{"id": id, "secret": secret, "expires_at": expires, "server_pin": security.serverPin, "ca_sha256": sha256Hex(security.handler.enrollmentCA), "install_path": "/installscript-" + secret + ".sh"})
}

func normalizeOnboardingTargets(groupIDs, tags []string) ([]string, []string, error) {
	groups := []string{}
	seenGroups := map[string]bool{}
	for _, value := range groupIDs {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if len(value) > 128 {
			return nil, nil, errors.New("group id is too long")
		}
		if !seenGroups[value] {
			seenGroups[value] = true
			groups = append(groups, value)
		}
	}
	cleanTags := []string{}
	seenTags := map[string]bool{}
	for _, value := range tags {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if len(value) > 128 {
			return nil, nil, errors.New("tag is too long")
		}
		if !seenTags[value] {
			seenTags[value] = true
			cleanTags = append(cleanTags, value)
		}
	}
	return groups, cleanTags, nil
}

func (security *AgentSecurity) getInstallStatus(response http.ResponseWriter, request *http.Request) {
	var expires, created int64
	var status string
	var agentID, agentStatus sql.NullString
	var lastSeen sql.NullInt64
	err := security.handler.db.QueryRowContext(request.Context(), `SELECT i.expires_at, i.created_at, i.status, i.agent_id, a.status, a.last_seen_at FROM agent_installs i LEFT JOIN agents a ON a.id = i.agent_id WHERE i.public_id = ?`, request.PathValue("id")).Scan(&expires, &created, &status, &agentID, &agentStatus, &lastSeen)
	if err == sql.ErrNoRows {
		http.NotFound(response, request)
		return
	}
	if err != nil {
		serverError(response, err)
		return
	}
	workflow := "waiting"
	if lastSeen.Valid {
		workflow = "active"
	} else if agentID.Valid {
		workflow = "enrolled"
	} else if time.Now().Unix() >= created+300 {
		workflow = "stale"
	}
	if status == "revoked" {
		workflow = "revoked"
	}
	jsonResponse(response, http.StatusOK, map[string]any{"status": workflow, "install_status": status, "expires_at": expires, "agent_id": nullableString(agentID.String), "agent_status": nullableString(agentStatus.String), "last_seen_at": nullableInt(lastSeen)})
}

func (security *AgentSecurity) listInstalls(response http.ResponseWriter, request *http.Request) {
	rows, err := security.handler.db.QueryContext(request.Context(), `SELECT public_id, expires_at, max_downloads, download_count, status, agent_id, first_ip, created_at, downloaded_at, enrolled_at, revoked_at FROM agent_installs ORDER BY created_at DESC`)
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var publicID, status, firstIP sql.NullString
		var agentID sql.NullString
		var expires, maxDownloads, downloads, created int64
		var downloaded, enrolled, revoked sql.NullInt64
		if err := rows.Scan(&publicID, &expires, &maxDownloads, &downloads, &status, &agentID, &firstIP, &created, &downloaded, &enrolled, &revoked); err != nil {
			serverError(response, err)
			return
		}
		items = append(items, map[string]any{"id": nullableString(publicID.String), "expires_at": expires, "max_downloads": maxDownloads, "download_count": downloads, "status": status, "agent_id": nullableString(agentID.String), "first_ip": firstIP.String, "created_at": created, "downloaded_at": nullableInt(downloaded), "enrolled_at": nullableInt(enrolled), "revoked_at": nullableInt(revoked)})
	}
	jsonResponse(response, http.StatusOK, items)
}

func (security *AgentSecurity) revokeInstall(response http.ResponseWriter, request *http.Request) {
	tx, err := security.handler.db.BeginTx(request.Context(), nil)
	if err != nil {
		serverError(response, err)
		return
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(request.Context(), `UPDATE agent_installs SET status = 'revoked', revoked_at = unixepoch() WHERE public_id = ? AND status IN ('active', 'used')`, request.PathValue("id"))
	if err != nil {
		serverError(response, err)
		return
	}
	changed, _ := result.RowsAffected()
	if changed != 1 {
		http.NotFound(response, request)
		return
	}
	if _, err := tx.ExecContext(request.Context(), `UPDATE enrollment_tokens SET used_at = COALESCE(used_at, unixepoch()) WHERE token_hash = (SELECT token_hash FROM agent_installs WHERE public_id = ?)`, request.PathValue("id")); err != nil {
		serverError(response, err)
		return
	}
	if _, err := tx.ExecContext(request.Context(), `UPDATE agent_certificates SET revoked_at = unixepoch() WHERE agent_id = (SELECT agent_id FROM agent_installs WHERE public_id = ?) AND revoked_at IS NULL`, request.PathValue("id")); err != nil {
		serverError(response, err)
		return
	}
	if err := tx.Commit(); err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, map[string]string{"status": "revoked"})
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (security *AgentSecurity) getCA(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Content-Type", "application/x-pem-file")
	_, _ = response.Write(security.ca.CAPEM())
}

type enrollmentInput struct {
	CSR            string   `json:"csr"`
	DisplayName    string   `json:"display_name"`
	Hostname       string   `json:"hostname"`
	PrimaryIP      string   `json:"primary_ip"`
	AgentVersion   string   `json:"agent_version"`
	OSFamily       string   `json:"os_family"`
	OSDistribution string   `json:"os_distribution"`
	OSVersion      string   `json:"os_version"`
	Tags           []string `json:"tags"`
}

func (security *AgentSecurity) enroll(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("Referrer-Policy", "no-referrer")
	if request.TLS == nil || !request.TLS.HandshakeComplete {
		http.Error(response, "HTTPS required", http.StatusForbidden)
		return
	}
	token := request.Header.Get("X-Enrollment-Token")
	secret, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(secret) != 32 || base64.RawURLEncoding.EncodeToString(secret) != token {
		http.Error(response, "invalid enrollment token", http.StatusUnauthorized)
		return
	}
	hash := sha256.Sum256(secret)
	var valid int
	err = security.handler.db.QueryRowContext(request.Context(), `SELECT 1 FROM enrollment_tokens WHERE token_hash = ? AND used_at IS NULL AND expires_at > unixepoch()`, hash[:]).Scan(&valid)
	if err != nil {
		http.Error(response, "invalid enrollment token", http.StatusUnauthorized)
		return
	}
	request.Body = http.MaxBytesReader(response, request.Body, 128<<10)
	var input enrollmentInput
	if !decode(request, &input) || strings.TrimSpace(input.Hostname) == "" || len(input.Hostname) > 255 {
		http.Error(response, "invalid enrollment request", http.StatusBadRequest)
		return
	}
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		serverError(response, err)
		return
	}
	id := hex.EncodeToString(idBytes)
	certificate, err := security.ca.SignClientCSR([]byte(input.CSR), id, agentCertificateValidity)
	if err != nil {
		http.Error(response, "invalid CSR or unavailable CA", http.StatusBadRequest)
		return
	}
	block, _ := pem.Decode(certificate)
	parsed, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		serverError(response, err)
		return
	}
	if input.DisplayName == "" {
		input.DisplayName = input.Hostname
	}
	metadata, _ := json.Marshal(map[string]any{"os_family": input.OSFamily, "os_distribution": input.OSDistribution, "os_version": input.OSVersion, "tags": input.Tags})
	tx, err := security.handler.db.BeginTx(request.Context(), nil)
	if err != nil {
		serverError(response, err)
		return
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(request.Context(), `UPDATE enrollment_tokens SET used_at = unixepoch() WHERE token_hash = ? AND used_at IS NULL AND expires_at > unixepoch()`, hash[:])
	if err != nil {
		serverError(response, err)
		return
	}
	changed, err := result.RowsAffected()
	if err != nil {
		serverError(response, err)
		return
	}
	if changed != 1 {
		http.Error(response, "invalid enrollment token", http.StatusUnauthorized)
		return
	}
	var targetGroupsJSON, targetTagsJSON string
	if err = tx.QueryRowContext(request.Context(), `SELECT target_group_ids_json, target_tags_json FROM agent_installs WHERE token_hash = ? AND revoked_at IS NULL`, hash[:]).Scan(&targetGroupsJSON, &targetTagsJSON); err != nil && err != sql.ErrNoRows {
		serverError(response, err)
		return
	}
	if targetTagsJSON != "" {
		var targetTags []string
		if json.Unmarshal([]byte(targetTagsJSON), &targetTags) == nil {
			metadata, _ = json.Marshal(map[string]any{"os_family": input.OSFamily, "os_distribution": input.OSDistribution, "os_version": input.OSVersion, "tags": targetTags})
		}
	}
	fp := fingerprint(parsed.Raw)
	_, err = tx.ExecContext(request.Context(), `INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status, metadata_json) VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?)`, id, input.DisplayName, input.Hostname, input.PrimaryIP, input.AgentVersion, id, fp, string(metadata))
	if err == nil {
		_, err = tx.ExecContext(request.Context(), `INSERT INTO agent_certificates (fingerprint, agent_id, expires_at) VALUES (?, ?, ?)`, fp, id, parsed.NotAfter.Unix())
	}
	if err == nil && targetGroupsJSON != "" {
		var targetGroups []string
		if json.Unmarshal([]byte(targetGroupsJSON), &targetGroups) != nil {
			err = errors.New("invalid onboarding groups")
		}
		for _, groupID := range targetGroups {
			if err != nil {
				break
			}
			var exists int
			if err = tx.QueryRowContext(request.Context(), `SELECT 1 FROM groups WHERE id = ?`, groupID).Scan(&exists); err == nil {
				_, err = tx.ExecContext(request.Context(), `INSERT INTO agent_groups (agent_id, group_id) VALUES (?, ?)`, id, groupID)
			}
		}
	}
	if err == nil {
		_, err = tx.ExecContext(request.Context(), `INSERT INTO agent_groups (agent_id, group_id) SELECT ?, groups.id FROM groups WHERE groups.name = 'Default' AND NOT EXISTS (SELECT 1 FROM agent_groups WHERE agent_id = ?) ON CONFLICT DO NOTHING`, id, id)
	}
	if err == nil {
		err = notification.Enqueue(tx, notification.Event{
			Key:           "agent:" + id + ":created",
			Kind:          notification.AgentCreated,
			AggregateType: "agent",
			AggregateID:   id,
			Payload: map[string]any{
				"agent_id":     id,
				"display_name": input.DisplayName,
				"hostname":     input.Hostname,
				"status":       "pending",
			},
		})
	}
	if err == nil {
		_, err = tx.ExecContext(request.Context(), `UPDATE agent_installs SET agent_id = ?, enrolled_at = unixepoch(), status = 'used' WHERE token_hash = ? AND revoked_at IS NULL`, id, hash[:])
	}
	if err != nil {
		serverError(response, err)
		return
	}
	if err = tx.Commit(); err != nil {
		serverError(response, err)
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	jsonResponse(response, http.StatusCreated, map[string]any{"id": id, "status": "pending", "certificate": string(certificate), "ca_certificate": string(security.ca.CAPEM()), "expires_at": parsed.NotAfter.Unix()})
}

func (security *AgentSecurity) renew(response http.ResponseWriter, request *http.Request) {
	identity := request.Context().Value(agentIdentityKey{}).(agentIdentity)
	request.Body = http.MaxBytesReader(response, request.Body, 128<<10)
	var input struct {
		CSR string `json:"csr"`
	}
	if !decode(request, &input) {
		http.Error(response, "invalid request", http.StatusBadRequest)
		return
	}
	certificate, err := security.ca.SignClientCSR([]byte(input.CSR), identity.id, agentCertificateValidity)
	if err != nil {
		http.Error(response, "invalid CSR or unavailable CA", http.StatusBadRequest)
		return
	}
	block, _ := pem.Decode(certificate)
	parsed, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		serverError(response, err)
		return
	}
	result, err := security.handler.db.ExecContext(request.Context(), `INSERT INTO agent_certificates (fingerprint, agent_id, expires_at) SELECT ?, a.id, ? FROM agents a JOIN agent_certificates c ON c.agent_id = a.id WHERE a.id = ? AND a.status IN ('pending', 'approved') AND c.fingerprint = ? AND c.revoked_at IS NULL AND c.expires_at > unixepoch()`, fingerprint(parsed.Raw), parsed.NotAfter.Unix(), identity.id, fingerprint(request.TLS.PeerCertificates[0].Raw))
	if err != nil {
		serverError(response, err)
		return
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		http.Error(response, "client certificate not authorized", http.StatusUnauthorized)
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	jsonResponse(response, http.StatusCreated, map[string]any{"id": identity.id, "certificate": string(certificate), "expires_at": parsed.NotAfter.Unix()})
}
