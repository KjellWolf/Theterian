// Package webtls manages a self-signed web server certificate independent of the agent CA.
package webtls

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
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
	"time"
)

const FileName = "web.pem"

const DefaultValidity = 365 * 24 * time.Hour

// Options specifies certificate SANs and the validity of newly created certificates.
// With no SANs, localhost and 127.0.0.1 are used. A zero validity uses DefaultValidity;
// otherwise the validity must be at least one minute.
type Options struct {
	DNSNames    []string
	IPAddresses []net.IP
	Validity    time.Duration
}

// LoadOrCreate loads or creates a self-signed server certificate in dir/FileName.
// The directory and its parents must not be writable by untrusted users. Existing
// material must be valid, secure, and have exactly the requested SANs; it is never
// replaced or renewed automatically. Validity applies only to initial creation.
func LoadOrCreate(dir string, options Options) (tls.Certificate, error) {
	options, err := normalizeOptions(options)
	if err != nil {
		return tls.Certificate{}, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return tls.Certificate{}, fmt.Errorf("create web TLS directory: %w", err)
	}
	if err := validateDir(dir); err != nil {
		return tls.Certificate{}, err
	}
	path := filepath.Join(dir, FileName)
	certificate, err := load(path, options)
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		return certificate, err
	}
	data, err := generate(options)
	if err != nil {
		return tls.Certificate{}, err
	}
	if err := publish(dir, path, data, false); err != nil && !errors.Is(err, os.ErrExist) {
		return tls.Certificate{}, fmt.Errorf("publish web TLS certificate: %w", err)
	}
	return load(path, options)
}

// Renew explicitly replaces an existing intact web certificate, even if expired or
// its SANs differ. The directory and parents must not be writable by untrusted
// users; administrators must serialize renewal and other changes to the file.
func Renew(dir string, options Options) (tls.Certificate, error) {
	options, err := normalizeOptions(options)
	if err != nil {
		return tls.Certificate{}, err
	}
	if err := validateDir(dir); err != nil {
		return tls.Certificate{}, err
	}
	path := filepath.Join(dir, FileName)
	if _, err := loadIntegrity(path); err != nil {
		return tls.Certificate{}, err
	}
	data, err := generate(options)
	if err != nil {
		return tls.Certificate{}, err
	}
	if err := publish(dir, path, data, true); err != nil {
		return tls.Certificate{}, fmt.Errorf("publish renewed web TLS certificate: %w", err)
	}
	return load(path, options)
}

func normalizeOptions(options Options) (Options, error) {
	if options.Validity == 0 {
		options.Validity = DefaultValidity
	}
	if options.Validity < time.Minute {
		return Options{}, errors.New("certificate validity must be at least one minute")
	}
	if len(options.DNSNames)+len(options.IPAddresses) == 0 {
		options.DNSNames = []string{"localhost"}
		options.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	}
	if err := validateSANs(options); err != nil {
		return Options{}, err
	}
	return options, nil
}

func validateDir(dir string) error {
	info, err := os.Lstat(filepath.Clean(dir))
	if err != nil {
		return fmt.Errorf("inspect web TLS directory: %w", err)
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 || info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return errors.New("web TLS directory must be a directory with mode 0700")
	}
	return nil
}

func validateSANs(options Options) error {
	for _, name := range options.DNSNames {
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
	for _, ip := range options.IPAddresses {
		if ip.To16() == nil {
			return errors.New("invalid IP SAN")
		}
	}
	return nil
}

func generate(options Options) ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	if serial.Sign() == 0 {
		serial.SetInt64(1)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "Thetherian Web"},
		NotBefore:    now.Add(-time.Minute), NotAfter: now.Add(options.Validity),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              options.DNSNames, IPAddresses: options.IPAddresses,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return nil, err
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER})...), nil
}

func publish(dir, path string, data []byte, replace bool) error {
	file, err := os.CreateTemp(dir, ".webtls-*")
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
	if replace {
		err = os.Rename(file.Name(), path)
	} else {
		err = os.Link(file.Name(), path)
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

func load(path string, options Options) (tls.Certificate, error) {
	certificate, err := loadIntegrity(path)
	if err != nil {
		return tls.Certificate{}, err
	}
	cert := certificate.Leaf
	now := time.Now()
	if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
		return tls.Certificate{}, errors.New("web certificate is not currently valid")
	}
	if !sameSANs(cert, options) {
		return tls.Certificate{}, errors.New("web certificate SANs do not match configuration")
	}
	return certificate, nil
}

func loadIntegrity(path string) (tls.Certificate, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("load web TLS certificate: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return tls.Certificate{}, errors.New("web TLS file must be a regular file with mode 0600")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return tls.Certificate{}, err
	}
	certBlock, rest := decode(data, "CERTIFICATE")
	keyBlock, rest := decode(rest, "PRIVATE KEY")
	if certBlock == nil || keyBlock == nil || len(bytes.TrimSpace(rest)) != 0 {
		return tls.Certificate{}, errors.New("invalid web TLS PEM pair")
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("parse web certificate: %w", err)
	}
	private, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("parse web private key: %w", err)
	}
	key, ok := private.(crypto.Signer)
	if !ok {
		return tls.Certificate{}, errors.New("web private key cannot sign")
	}
	publicDER, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil || !bytes.Equal(publicDER, cert.RawSubjectPublicKeyInfo) {
		return tls.Certificate{}, errors.New("web certificate and private key do not match")
	}
	if cert.IsCA || !cert.BasicConstraintsValid || cert.KeyUsage&x509.KeyUsageDigitalSignature == 0 || len(cert.ExtKeyUsage) != 1 || cert.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth || !bytes.Equal(cert.RawIssuer, cert.RawSubject) {
		return tls.Certificate{}, errors.New("invalid web certificate constraints")
	}
	if err := cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature); err != nil {
		return tls.Certificate{}, fmt.Errorf("invalid web certificate signature: %w", err)
	}
	if !cert.NotAfter.After(cert.NotBefore) {
		return tls.Certificate{}, errors.New("invalid web certificate validity interval")
	}
	return tls.Certificate{Certificate: [][]byte{cert.Raw}, PrivateKey: key, Leaf: cert}, nil
}

func decode(data []byte, blockType string) (*pem.Block, []byte) {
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

func sameSANs(cert *x509.Certificate, options Options) bool {
	if len(cert.DNSNames) != len(options.DNSNames) || len(cert.IPAddresses) != len(options.IPAddresses) || len(cert.EmailAddresses) != 0 || len(cert.URIs) != 0 {
		return false
	}
	names := make(map[string]int)
	for _, name := range cert.DNSNames {
		names[name]++
	}
	for _, name := range options.DNSNames {
		names[name]--
		if names[name] < 0 {
			return false
		}
	}
	ips := make(map[string]int)
	for _, ip := range cert.IPAddresses {
		ips[ip.String()]++
	}
	for _, ip := range options.IPAddresses {
		ips[ip.String()]--
		if ips[ip.String()] < 0 {
			return false
		}
	}
	return true
}
