package pki

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newTestAuthority(t *testing.T) (*Authority, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "pki")
	authority, err := Init(dir, 365*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return authority, dir
}

func testCSR(t *testing.T, key *ecdsa.PrivateKey) []byte {
	t.Helper()
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: "untrusted", Organization: []string{"untrusted"}},
		DNSNames: []string{"attacker.example"},
	}, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})
}

func parseCert(t *testing.T, data []byte) *x509.Certificate {
	t.Helper()
	block, _ := pem.Decode(data)
	if block == nil {
		t.Fatal("no certificate PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func roots(t *testing.T, authority *Authority) *x509.CertPool {
	t.Helper()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(authority.CAPEM()) {
		t.Fatal("CA cannot be loaded")
	}
	return pool
}

func TestPersistenceServerSANAndRenewal(t *testing.T) {
	authority, dir := newTestAuthority(t)
	ca := authority.CAPEM()
	server, err := authority.IssueServer([]string{"server.example", "localhost"}, []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("2001:db8::1")}, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"server.example", "localhost", "127.0.0.1", "2001:db8::1"} {
		if _, err := server.Leaf.Verify(x509.VerifyOptions{Roots: roots(t, authority), DNSName: name}); err != nil {
			t.Errorf("verify %q: %v", name, err)
		}
	}
	if _, err := server.Leaf.Verify(x509.VerifyOptions{Roots: roots(t, authority), DNSName: "other.example"}); err == nil {
		t.Fatal("unexpected SAN accepted")
	}
	if _, err := server.Leaf.Verify(x509.VerifyOptions{Roots: x509.NewCertPool(), DNSName: "server.example"}); err == nil {
		t.Fatal("untrusted CA accepted")
	}
	loaded, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ca, loaded.CAPEM()) {
		t.Fatal("CA changed on load")
	}
	restored, err := loaded.LoadServer()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(server.Certificate[0], restored.Certificate[0]) {
		t.Fatal("server certificate changed on load")
	}
	renewed, err := loaded.IssueServer([]string{"new.example"}, nil, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if renewed.Leaf.SerialNumber.Cmp(server.Leaf.SerialNumber) == 0 {
		t.Fatal("renewal reused serial")
	}
	if err := renewed.Leaf.VerifyHostname("new.example"); err != nil {
		t.Fatal(err)
	}
	if err := renewed.Leaf.VerifyHostname("server.example"); err == nil {
		t.Fatal("old SAN retained")
	}
	if !bytes.Equal(ca, loaded.CAPEM()) {
		t.Fatal("CA changed on renewal")
	}
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
}

func TestClientCSR(t *testing.T) {
	authority, _ := newTestAuthority(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csr := testCSR(t, key)
	certPEM, err := authority.SignClientCSR(csr, "agent-123", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	cert := parseCert(t, certPEM)
	publicDER, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(publicDER, cert.RawSubjectPublicKeyInfo) {
		t.Fatal("client key not retained")
	}
	if cert.Subject.CommonName != "agent-123" || len(cert.Subject.Organization) != 0 || len(cert.DNSNames) != 0 || cert.IsCA {
		t.Fatal("untrusted CSR identity or extensions copied")
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots(t, authority), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatal(err)
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots(t, authority), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err == nil {
		t.Fatal("client certificate accepted for server auth")
	}
	block, _ := pem.Decode(csr)
	block.Bytes[len(block.Bytes)-1] ^= 1
	if _, err := authority.SignClientCSR(pem.EncodeToMemory(block), "agent-123", time.Hour); err == nil {
		t.Fatal("tampered CSR accepted")
	}
	if _, err := authority.SignClientCSR(csr, "", time.Hour); err == nil {
		t.Fatal("empty identity accepted")
	}
	if _, err := authority.SignClientCSR(csr, "agent-123", 366*24*time.Hour); err == nil {
		t.Fatal("certificate outlives CA")
	}
	if _, err := authority.SignClientCSR(append(csr, csr...), "agent-123", time.Hour); err == nil {
		t.Fatal("multiple CSR blocks accepted")
	}
	if _, err := authority.SignClientCSR(append([]byte("garbage\n"), csr...), "agent-123", time.Hour); err == nil {
		t.Fatal("CSR with extra prefix accepted")
	}
	renewed, err := authority.SignClientCSR(csr, "agent-123", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if parseCert(t, renewed).SerialNumber.Cmp(cert.SerialNumber) == 0 {
		t.Fatal("client renewal reused serial")
	}
}

func TestWeakCSRKey(t *testing.T) {
	authority, _ := newTestAuthority(t)
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		t.Fatal(err)
	}
	csr := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})
	if _, err := authority.SignClientCSR(csr, "agent", time.Hour); err == nil {
		t.Fatal("weak RSA key accepted")
	}
}

func TestInvalidSANs(t *testing.T) {
	authority, _ := newTestAuthority(t)
	for _, test := range []struct {
		names []string
		ips   []net.IP
	}{
		{}, {names: []string{"127.0.0.1"}}, {names: []string{"*.example.com"}},
		{names: []string{"bad..example"}}, {names: []string{"-bad.example"}}, {ips: []net.IP{{1, 2, 3}}},
	} {
		if _, err := authority.IssueServer(test.names, test.ips, time.Hour); err == nil {
			t.Errorf("accepted invalid SANs: %+v", test)
		}
	}
}

func TestCAFailureNeverReplacesMaterial(t *testing.T) {
	authority, dir := newTestAuthority(t)
	if _, err := authority.IssueServer([]string{"server.example"}, nil, time.Hour); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, caFile)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Init(dir, time.Hour); err == nil {
		t.Fatal("existing CA replaced")
	}
	if err := os.WriteFile(path, append([]byte("garbage\n"), original...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("CA with extra prefix loaded")
	}
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("broken CA loaded")
	}
	if _, err := Init(dir, time.Hour); err == nil {
		t.Fatal("broken CA replaced")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "broken" {
		t.Fatalf("broken CA changed: %q, %v", data, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("missing CA accepted")
	}
	if _, err := Init(dir, time.Hour); err == nil {
		t.Fatal("missing CA recreated over existing server")
	}
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
}

func TestServerRecoveryAndCorruption(t *testing.T) {
	authority, dir := newTestAuthority(t)
	path := filepath.Join(dir, serverFile)
	if _, err := authority.LoadServer(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing server: %v", err)
	}
	if _, err := authority.IssueServer([]string{"server.example"}, nil, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := authority.IssueServer([]string{"server.example"}, nil, time.Hour); err == nil {
		t.Fatal("corrupt server overwritten")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "broken" {
		t.Fatalf("corrupt server changed: %q, %v", data, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := authority.IssueServer([]string{"server.example"}, nil, time.Hour); err != nil {
		t.Fatal(err)
	}
}

func TestKeyPermissionsAndSymlinks(t *testing.T) {
	authority, dir := newTestAuthority(t)
	if _, err := authority.IssueServer([]string{"server.example"}, nil, time.Hour); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{caFile, serverFile} {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Errorf("%s permissions: %o", name, info.Mode().Perm())
		}
		if err := os.Chmod(path, 0640); err != nil {
			t.Fatal(err)
		}
		if name == caFile {
			_, err = Open(dir)
		} else {
			_, err = authority.LoadServer()
		}
		if err == nil {
			t.Errorf("%s insecure permissions accepted", name)
		}
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dir, 0750); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("insecure directory accepted")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other.pem")
	if err := os.Rename(filepath.Join(dir, caFile), other); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(dir, caFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("CA symlink accepted")
	}
}

func TestMutualTLSHandshake(t *testing.T) {
	authority, _ := newTestAuthority(t)
	serverCert, err := authority.IssueServer([]string{"server.example"}, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	clientKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	clientPEM, err := authority.SignClientCSR(testCSR(t, clientKey), "agent-123", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(clientKey)
	if err != nil {
		t.Fatal(err)
	}
	clientCert, err := tls.X509KeyPair(clientPEM, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
	if err != nil {
		t.Fatal(err)
	}
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()
	if err := serverConn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := clientConn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	server := tls.Server(serverConn, &tls.Config{Certificates: []tls.Certificate{serverCert}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots(t, authority), MinVersion: tls.VersionTLS12})
	client := tls.Client(clientConn, &tls.Config{Certificates: []tls.Certificate{clientCert}, RootCAs: roots(t, authority), ServerName: "server.example", MinVersion: tls.VersionTLS12})
	serverResult := make(chan error, 1)
	go func() { serverResult <- server.Handshake() }()
	if err := client.Handshake(); err != nil {
		t.Fatal(err)
	}
	if err := <-serverResult; err != nil {
		t.Fatal(err)
	}
	if server.ConnectionState().PeerCertificates[0].Subject.CommonName != "agent-123" {
		t.Fatal("incorrect client identity")
	}
}

func TestExpiredServerCanBeRenewed(t *testing.T) {
	authority, dir := newTestAuthority(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-2 * time.Hour), NotAfter: time.Now().Add(-time.Hour),
		DNSNames: []string{"server.example"}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, authority.cert, key.Public(), authority.key)
	if err != nil {
		t.Fatal(err)
	}
	data, err := encodePair(der, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeAtomic(dir, serverFile, data, true); err != nil {
		t.Fatal(err)
	}
	if _, err := authority.LoadServer(); err == nil {
		t.Fatal("expired server certificate accepted")
	}
	if _, err := authority.IssueServer([]string{"server.example"}, nil, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := authority.LoadServer(); err != nil {
		t.Fatal(err)
	}
}

func TestMismatchedCAKeyRejected(t *testing.T) {
	_, dir := newTestAuthority(t)
	other, _ := newTestAuthority(t)
	_, originalKey, err := readPair(filepath.Join(dir, caFile))
	if err != nil {
		t.Fatal(err)
	}
	mismatch, err := encodePair(other.cert.Raw, originalKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, caFile), mismatch, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("mismatched CA certificate and key accepted")
	}
	if _, err := Init(dir, time.Hour); err == nil {
		t.Fatal("mismatched CA replaced")
	}
}
