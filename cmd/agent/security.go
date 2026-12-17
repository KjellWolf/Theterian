package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"thetherian/internal/version"
)

func httpsOrigin(address string) (string, error) {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Opaque != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") || strings.Contains(parsed.Host, "%") {
		return "", fmt.Errorf("invalid HTTPS origin %q", address)
	}
	return "https://" + parsed.Host, nil
}

type storedIdentity struct {
	ID          string `json:"id"`
	Certificate string `json:"certificate"`
	PrivateKey  string `json:"private_key"`
}

type secureAgent struct {
	mu        sync.RWMutex
	identity  storedIdentity
	cert      tls.Certificate
	client    *http.Client
	transport *http.Transport
	path      string
}

func tlsClient(caPath string, getCertificate func(*tls.CertificateRequestInfo) (*tls.Certificate, error)) (*http.Client, *http.Transport, error) {
	ca, err := os.ReadFile(caPath)
	if err != nil {
		return nil, nil, fmt.Errorf("read server CA: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, nil, fmt.Errorf("server CA contains no certificates")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, GetClientCertificate: getCertificate}, Proxy: nil}
	if getCertificate != nil {
		transport.DialTLSContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			connection, err := (&net.Dialer{}).DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			requested := false
			config := transport.TLSClientConfig.Clone()
			hostname, _, err := net.SplitHostPort(address)
			if err != nil {
				connection.Close()
				return nil, err
			}
			config.ServerName = hostname
			config.GetClientCertificate = func(info *tls.CertificateRequestInfo) (*tls.Certificate, error) {
				requested = true
				return getCertificate(info)
			}
			secure := tls.Client(connection, config)
			if err = secure.HandshakeContext(ctx); err != nil {
				connection.Close()
				return nil, err
			}
			if !requested {
				connection.Close()
				return nil, fmt.Errorf("server did not request an agent certificate")
			}
			return secure, nil
		}
	}
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return client, transport, nil
}

func parseIdentity(identity storedIdentity) (tls.Certificate, error) {
	if identity.ID == "" {
		return tls.Certificate{}, fmt.Errorf("missing agent ID")
	}
	certificate, err := tls.X509KeyPair([]byte(identity.Certificate), []byte(identity.PrivateKey))
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("invalid agent identity: %w", err)
	}
	leaf, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil || leaf.Subject.CommonName != identity.ID || time.Now().Before(leaf.NotBefore) || !time.Now().Before(leaf.NotAfter) {
		return tls.Certificate{}, fmt.Errorf("agent certificate identity or validity mismatch")
	}
	certificate.Leaf = leaf
	return certificate, nil
}

func saveIdentity(path string, identity storedIdentity) error {
	data, err := json.Marshal(identity)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".identity-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err = file.Chmod(0o600); err == nil {
		_, err = file.Write(data)
	}
	if err == nil {
		err = file.Sync()
	}
	if err == nil {
		err = file.Close()
	}
	if err == nil {
		err = os.Rename(file.Name(), path)
	}
	return err
}

func newCSR(key *ecdsa.PrivateKey) (string, error) {
	request, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{}}, key)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: request})), nil
}

func enroll(configuration agentConfig, token string) (storedIdentity, error) {
	origin, err := httpsOrigin(configuration.EnrollmentAddress)
	if err != nil {
		return storedIdentity{}, err
	}
	client, transport, err := tlsClient(configuration.ServerCAFile, nil)
	if err != nil {
		return storedIdentity{}, err
	}
	defer transport.CloseIdleConnections()
	if pin := os.Getenv("THETHERIAN_SERVER_SPKI_PIN"); pin != "" {
		encoded := strings.TrimPrefix(pin, "sha256//")
		expected, decodeErr := base64.StdEncoding.DecodeString(encoded)
		if !strings.HasPrefix(pin, "sha256//") || decodeErr != nil || len(expected) != sha256.Size || base64.StdEncoding.EncodeToString(expected) != encoded {
			return storedIdentity{}, fmt.Errorf("invalid enrollment server SPKI pin")
		}
		transport.TLSClientConfig.VerifyConnection = func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 {
				return fmt.Errorf("missing enrollment server certificate")
			}
			actual := sha256.Sum256(state.PeerCertificates[0].RawSubjectPublicKeyInfo)
			if subtle.ConstantTimeCompare(expected, actual[:]) != 1 {
				return fmt.Errorf("enrollment server SPKI pin mismatch; generate a new installation command")
			}
			return nil
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return storedIdentity{}, err
	}
	keyBytes, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return storedIdentity{}, err
	}
	csr, err := newCSR(key)
	if err != nil {
		return storedIdentity{}, err
	}
	hostname, err := agentHostname()
	if err != nil {
		return storedIdentity{}, err
	}
	family, distribution, osVersion := operatingSystem(readOSRelease())
	body, err := json.Marshal(map[string]any{"csr": csr, "hostname": hostname, "display_name": hostname, "primary_ip": localAddress(), "agent_version": version.Full(), "os_family": family, "os_distribution": distribution, "os_version": osVersion, "tags": configuration.Tags})
	if err != nil {
		return storedIdentity{}, err
	}
	request, err := http.NewRequest(http.MethodPost, origin+"/api/enrollment", bytes.NewReader(body))
	if err != nil {
		return storedIdentity{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Enrollment-Token", token)
	response, err := client.Do(request)
	if err != nil {
		return storedIdentity{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		return storedIdentity{}, fmt.Errorf("enrollment returned HTTP %s", response.Status)
	}
	var result storedIdentity
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&result); err != nil {
		return storedIdentity{}, err
	}
	result.PrivateKey = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyBytes}))
	if _, err := parseIdentity(result); err != nil {
		return storedIdentity{}, err
	}
	if err := saveIdentity(configuration.IdentityFile, result); err != nil {
		return storedIdentity{}, fmt.Errorf("persist identity after enrollment: %w", err)
	}
	return result, nil
}

func loadSecureAgent(configuration agentConfig, token string) (*secureAgent, error) {
	data, err := os.ReadFile(configuration.IdentityFile)
	var identity storedIdentity
	if os.IsNotExist(err) {
		if token == "" {
			return nil, fmt.Errorf("identity missing: provide enrollment token via --enroll stdin or enrollment_token_file")
		}
		identity, err = enroll(configuration, token)
	} else if err == nil {
		var info os.FileInfo
		info, err = os.Lstat(configuration.IdentityFile)
		if err == nil && (!info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0) {
			return nil, fmt.Errorf("identity file must be a regular file accessible only to its owner")
		}
		if err == nil {
			err = json.Unmarshal(data, &identity)
		}
	}
	if err != nil {
		return nil, err
	}
	certificate, err := parseIdentity(identity)
	if err != nil {
		return nil, err
	}
	agent := &secureAgent{identity: identity, cert: certificate, path: configuration.IdentityFile}
	agent.client, agent.transport, err = tlsClient(configuration.ServerCAFile, func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		agent.mu.RLock()
		defer agent.mu.RUnlock()
		certificate := agent.cert
		return &certificate, nil
	})
	return agent, err
}

func (agent *secureAgent) renew(configuration agentConfig) error {
	agent.mu.RLock()
	identity := agent.identity
	expires := agent.cert.Leaf.NotAfter
	agent.mu.RUnlock()
	if time.Until(expires) > 6*time.Hour {
		return nil
	}
	block, _ := pem.Decode([]byte(identity.PrivateKey))
	if block == nil {
		return fmt.Errorf("invalid private key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return err
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return fmt.Errorf("unsupported private key")
	}
	csr, err := newCSR(key)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"csr": csr})
	response, err := agent.client.Post(configuration.ServerAddress+"/api/agents/renew", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		return fmt.Errorf("certificate renewal returned HTTP %s", response.Status)
	}
	var result storedIdentity
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&result); err != nil {
		return err
	}
	if result.ID != identity.ID {
		return fmt.Errorf("renewal returned a different agent ID")
	}
	result.PrivateKey = identity.PrivateKey
	certificate, err := parseIdentity(result)
	if err != nil {
		return err
	}
	if !certificate.Leaf.NotAfter.After(expires) {
		return fmt.Errorf("renewal did not extend certificate validity")
	}
	if err := saveIdentity(agent.path, result); err != nil {
		return err
	}
	agent.mu.Lock()
	agent.identity, agent.cert = result, certificate
	agent.mu.Unlock()
	agent.transport.CloseIdleConnections()
	return nil
}
