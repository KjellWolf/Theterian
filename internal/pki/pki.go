// Package pki provides a local certificate authority and issues TLS certificates.
// It does not authenticate or authorize callers requesting certificates.
package pki

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	caFile     = "ca.pem"
	serverFile = "server.pem"
	maxCSRSize = 64 * 1024
)

// Authority holds a loaded CA. The directory must be protected from untrusted writers.
type Authority struct {
	dir  string
	cert *x509.Certificate
	key  crypto.Signer
	mu   sync.Mutex
}

// Init creates a new CA only when no CA file exists. It never replaces one.
// A partially initialized directory must be inspected by an operator before retrying.
func Init(dir string, validity time.Duration) (*Authority, error) {
	if validity <= 0 {
		return nil, errors.New("CA validity must be positive")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := checkDir(dir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	if len(entries) != 0 {
		return nil, errors.New("PKI directory must be empty for initialization")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := newSerial()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "Thetherian CA"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(validity),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return nil, err
	}
	data, err := encodePair(der, key)
	if err != nil {
		return nil, err
	}
	if err := writeAtomic(dir, caFile, data, false); err != nil {
		return nil, fmt.Errorf("create CA: %w", err)
	}
	return Open(dir)
}

// Open loads an existing CA. Missing, invalid, expired or insecure files are errors.
func Open(dir string) (*Authority, error) {
	if err := checkDir(dir); err != nil {
		return nil, err
	}
	cert, key, err := readPair(filepath.Join(dir, caFile))
	if err != nil {
		return nil, fmt.Errorf("load CA: %w", err)
	}
	if !cert.IsCA || !cert.BasicConstraintsValid || cert.KeyUsage&x509.KeyUsageCertSign == 0 || !bytes.Equal(cert.RawIssuer, cert.RawSubject) {
		return nil, errors.New("invalid CA constraints")
	}
	if err := cert.CheckSignatureFrom(cert); err != nil {
		return nil, fmt.Errorf("invalid CA signature: %w", err)
	}
	if err := validNow(cert); err != nil {
		return nil, fmt.Errorf("invalid CA: %w", err)
	}
	return &Authority{dir: dir, cert: cert, key: key}, nil
}

// CAPEM returns the public CA certificate, suitable for an explicitly trusted root pool.
func (authority *Authority) CAPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: authority.cert.Raw})
}

// IssueServer creates or renews the server certificate with exactly the supplied SANs.
// Existing invalid server material is not overwritten. A missing server file can be recreated.
func (authority *Authority) IssueServer(dnsNames []string, ipAddresses []net.IP, validity time.Duration) (tls.Certificate, error) {
	authority.mu.Lock()
	defer authority.mu.Unlock()
	if err := checkDir(authority.dir); err != nil {
		return tls.Certificate{}, err
	}
	if err := ValidateServerSANs(dnsNames, ipAddresses); err != nil {
		return tls.Certificate{}, err
	}
	if _, err := authority.loadServer(false); err != nil && !errors.Is(err, os.ErrNotExist) {
		return tls.Certificate{}, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	template, err := authority.leaf(validity)
	if err != nil {
		return tls.Certificate{}, err
	}
	template.DNSNames = append([]string(nil), dnsNames...)
	for _, ip := range ipAddresses {
		template.IPAddresses = append(template.IPAddresses, append(net.IP(nil), ip...))
	}
	template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	der, err := x509.CreateCertificate(rand.Reader, template, authority.cert, key.Public(), authority.key)
	if err != nil {
		return tls.Certificate{}, err
	}
	data, err := encodePair(der, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	if err := writeAtomic(authority.dir, serverFile, data, true); err != nil {
		return tls.Certificate{}, err
	}
	return authority.loadServer(true)
}

// LoadServer loads the existing, currently valid server certificate and private key.
func (authority *Authority) LoadServer() (tls.Certificate, error) {
	return authority.loadServer(true)
}

func (authority *Authority) loadServer(checkTime bool) (tls.Certificate, error) {
	if err := checkDir(authority.dir); err != nil {
		return tls.Certificate{}, err
	}
	cert, key, err := readPair(filepath.Join(authority.dir, serverFile))
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("load server: %w", err)
	}
	if cert.IsCA || len(cert.ExtKeyUsage) != 1 || cert.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth || len(cert.DNSNames)+len(cert.IPAddresses) == 0 {
		return tls.Certificate{}, errors.New("invalid server certificate constraints")
	}
	if err := cert.CheckSignatureFrom(authority.cert); err != nil {
		return tls.Certificate{}, fmt.Errorf("invalid server signature: %w", err)
	}
	if !bytes.Equal(cert.RawIssuer, authority.cert.RawSubject) {
		return tls.Certificate{}, errors.New("invalid server issuer")
	}
	if checkTime {
		if err := validNow(authority.cert); err != nil {
			return tls.Certificate{}, err
		}
		if err := validNow(cert); err != nil {
			return tls.Certificate{}, err
		}
	}
	return tls.Certificate{Certificate: [][]byte{cert.Raw}, PrivateKey: key, Leaf: cert}, nil
}

// SignClientCSR signs a PEM CSR after verifying proof of possession. commonName
// must be chosen by an authorized caller, not trusted from the CSR. Requested
// extensions and subject fields are not copied into the certificate.
func (authority *Authority) SignClientCSR(csrPEM []byte, commonName string, validity time.Duration) ([]byte, error) {
	if len(csrPEM) == 0 || len(csrPEM) > maxCSRSize {
		return nil, errors.New("invalid CSR size")
	}
	block, rest := decodePEM(csrPEM, "CERTIFICATE REQUEST")
	if block == nil || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("invalid CSR PEM")
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse CSR: %w", err)
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, fmt.Errorf("invalid CSR signature: %w", err)
	}
	if err := checkPublicKey(csr.PublicKey); err != nil {
		return nil, err
	}
	if strings.TrimSpace(commonName) != commonName || commonName == "" || len(commonName) > 64 {
		return nil, errors.New("invalid client common name")
	}
	template, err := authority.leaf(validity)
	if err != nil {
		return nil, err
	}
	template.Subject = pkix.Name{CommonName: commonName}
	template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	der, err := x509.CreateCertificate(rand.Reader, template, authority.cert, csr.PublicKey, authority.key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}

func (authority *Authority) leaf(validity time.Duration) (*x509.Certificate, error) {
	if validity <= 0 {
		return nil, errors.New("certificate validity must be positive")
	}
	if err := validNow(authority.cert); err != nil {
		return nil, fmt.Errorf("invalid CA: %w", err)
	}
	now := time.Now()
	end := now.Add(validity)
	if end.After(authority.cert.NotAfter) {
		return nil, errors.New("certificate validity exceeds CA validity")
	}
	serial, err := newSerial()
	if err != nil {
		return nil, err
	}
	start := now.Add(-time.Minute)
	if start.Before(authority.cert.NotBefore) {
		start = authority.cert.NotBefore
	}
	return &x509.Certificate{SerialNumber: serial, NotBefore: start, NotAfter: end, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature}, nil
}

func newSerial() (*big.Int, error) {
	for {
		serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
		if err != nil || serial == nil || serial.Sign() > 0 {
			return serial, err
		}
	}
}

func validNow(cert *x509.Certificate) error {
	now := time.Now()
	if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
		return errors.New("certificate is not currently valid")
	}
	return nil
}

func ValidateServerSANs(names []string, ips []net.IP) error {
	if len(names)+len(ips) == 0 {
		return errors.New("at least one server SAN is required")
	}
	for _, name := range names {
		if len(name) == 0 || len(name) > 253 || net.ParseIP(name) != nil {
			return fmt.Errorf("invalid DNS SAN %q", name)
		}
		for _, label := range strings.Split(name, ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return fmt.Errorf("invalid DNS SAN %q", name)
			}
			for _, char := range label {
				if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-') {
					return fmt.Errorf("invalid DNS SAN %q", name)
				}
			}
		}
	}
	for _, ip := range ips {
		if ip.To16() == nil {
			return errors.New("invalid IP SAN")
		}
	}
	return nil
}

func checkPublicKey(key any) error {
	switch public := key.(type) {
	case *rsa.PublicKey:
		if public.N.BitLen() >= 2048 && public.E >= 3 {
			return nil
		}
	case *ecdsa.PublicKey:
		if public.Curve == elliptic.P256() || public.Curve == elliptic.P384() || public.Curve == elliptic.P521() {
			return nil
		}
	case ed25519.PublicKey:
		if len(public) == ed25519.PublicKeySize {
			return nil
		}
	}
	return errors.New("unsupported or weak public key")
}

func encodePair(certDER []byte, key crypto.Signer) ([]byte, error) {
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})...), nil
}

func readPair(path string) (*x509.Certificate, crypto.Signer, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, nil, errors.New("private key file must be regular and inaccessible to group and others")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	certBlock, rest := decodePEM(data, "CERTIFICATE")
	if certBlock == nil {
		return nil, nil, errors.New("invalid certificate PEM")
	}
	keyBlock, rest := decodePEM(rest, "PRIVATE KEY")
	if keyBlock == nil || len(bytes.TrimSpace(rest)) != 0 {
		return nil, nil, errors.New("invalid private key PEM")
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, nil, err
	}
	private, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		return nil, nil, err
	}
	key, ok := private.(crypto.Signer)
	if !ok {
		return nil, nil, errors.New("private key cannot sign")
	}
	if err := checkPublicKey(key.Public()); err != nil {
		return nil, nil, err
	}
	publicDER, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil || !bytes.Equal(publicDER, cert.RawSubjectPublicKeyInfo) {
		return nil, nil, errors.New("certificate and private key do not match")
	}
	return cert, key, nil
}

func decodePEM(data []byte, blockType string) (*pem.Block, []byte) {
	data = bytes.TrimSpace(data)
	if !bytes.HasPrefix(data, []byte("-----BEGIN "+blockType+"-----")) {
		return nil, nil
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != blockType || len(block.Headers) != 0 {
		return nil, nil
	}
	return block, rest
}

func checkDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("PKI directory must be a directory inaccessible to group and others")
	}
	return nil
}

func writeAtomic(dir, name string, data []byte, replace bool) error {
	file, err := os.CreateTemp(dir, ".pki-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := file.Chmod(0600); err != nil {
		file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	target := filepath.Join(dir, name)
	if replace {
		err = os.Rename(file.Name(), target)
	} else {
		err = os.Link(file.Name(), target)
	}
	if err != nil {
		return err
	}
	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}
