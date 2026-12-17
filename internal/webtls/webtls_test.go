package webtls

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"thetherian/internal/pki"
)

func TestDefaultPersistenceAndPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "web")
	before := time.Now()
	first, err := LoadOrCreate(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"localhost", "127.0.0.1"} {
		if err := first.Leaf.VerifyHostname(name); err != nil {
			t.Errorf("verify %s: %v", name, err)
		}
	}
	if first.Leaf.NotBefore.After(before) || first.Leaf.NotAfter.Before(before.Add(DefaultValidity-time.Second)) || first.Leaf.NotAfter.After(time.Now().Add(DefaultValidity)) {
		t.Fatal("unexpected validity")
	}
	for path, mode := range map[string]os.FileMode{dir: 0700, filepath.Join(dir, FileName): 0600} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != mode {
			t.Fatalf("mode of %s: %v, %v", path, info, err)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	certBlock, rest := pem.Decode(data)
	keyBlock, rest := pem.Decode(rest)
	if certBlock == nil || certBlock.Type != "CERTIFICATE" || keyBlock == nil || keyBlock.Type != "PRIVATE KEY" || len(bytes.TrimSpace(rest)) != 0 {
		t.Fatal("file does not contain exactly one certificate and key")
	}
	second, err := LoadOrCreate(dir, Options{})
	if err != nil || !bytes.Equal(first.Certificate[0], second.Certificate[0]) {
		t.Fatalf("certificate changed on restart: %v", err)
	}
	after, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil || !bytes.Equal(data, after) {
		t.Fatalf("key pair changed on restart: %v", err)
	}
}

func TestCustomSANsAndIndependentCA(t *testing.T) {
	base := t.TempDir()
	authority, err := pki.Init(filepath.Join(base, "agent-ca"), 365*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ca := authority.CAPEM()
	options := Options{DNSNames: []string{"web.example", "host.example"}, IPAddresses: []net.IP{net.ParseIP("192.0.2.1"), net.ParseIP("2001:db8::1")}, Validity: 24 * time.Hour}
	dir := filepath.Join(base, "web")
	cert, err := LoadOrCreate(dir, options)
	if err != nil {
		t.Fatal(err)
	}
	if duration := cert.Leaf.NotAfter.Sub(cert.Leaf.NotBefore); duration != 24*time.Hour+time.Minute {
		t.Fatalf("unexpected configured validity: %v", duration)
	}
	for _, name := range []string{"web.example", "host.example", "192.0.2.1", "2001:db8::1"} {
		if err := cert.Leaf.VerifyHostname(name); err != nil {
			t.Errorf("verify %s: %v", name, err)
		}
	}
	if err := cert.Leaf.VerifyHostname("localhost"); err == nil {
		t.Fatal("default SAN leaked into custom configuration")
	}
	if cert.Leaf.IsCA || cert.Leaf.CheckSignature(cert.Leaf.SignatureAlgorithm, cert.Leaf.RawTBSCertificate, cert.Leaf.Signature) != nil {
		t.Fatal("web certificate is not a self-signed leaf")
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca)
	if _, err := cert.Leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "web.example"}); err == nil {
		t.Fatal("agent CA trusted the web certificate")
	}
	reopened, err := pki.Open(filepath.Join(base, "agent-ca"))
	if err != nil || !bytes.Equal(ca, reopened.CAPEM()) {
		t.Fatalf("agent CA changed: %v", err)
	}
	options.DNSNames[0] = "changed.example"
	if _, err := LoadOrCreate(dir, options); err == nil {
		t.Fatal("changed SAN configuration accepted")
	}
}

func TestInvalidMaterialIsNotReplaced(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "web")
	if _, err := LoadOrCreate(dir, Options{}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, FileName)
	for _, data := range [][]byte{[]byte("broken"), []byte("-----BEGIN CERTIFICATE-----\ninvalid\n-----END CERTIFICATE-----\n")} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOrCreate(dir, Options{}); err == nil {
			t.Fatal("invalid material accepted")
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("invalid material changed: %v", err)
		}
	}
}

func TestInvalidExistingPairs(t *testing.T) {
	options := Options{DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, Validity: time.Hour}
	valid, err := generate(options)
	if err != nil {
		t.Fatal(err)
	}
	other, err := generate(options)
	if err != nil {
		t.Fatal(err)
	}
	certBlock, _ := pem.Decode(valid)
	_, otherKey := pem.Decode(other)
	options.Validity = -time.Hour
	expired, err := generate(options)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"expired":        expired,
		"mismatched key": append(pem.EncodeToMemory(certBlock), otherKey...),
		"extra block":    append(append([]byte(nil), valid...), pem.EncodeToMemory(certBlock)...),
		"garbage prefix": append([]byte("garbage\n"), valid...),
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "web")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, FileName)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadOrCreate(dir, Options{}); err == nil {
				t.Fatal("invalid pair accepted")
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("invalid pair changed: %v", err)
			}
		})
	}
}

func TestInsecurePermissionsAndOptions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "web")
	if _, err := LoadOrCreate(dir, Options{}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, FileName)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(dir, Options{}); err == nil {
		t.Fatal("insecure file accepted")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(dir, Options{}); err == nil {
		t.Fatal("insecure directory accepted")
	}
	for _, options := range []Options{{Validity: -time.Second}, {Validity: time.Second}, {DNSNames: []string{"127.0.0.1"}}, {DNSNames: []string{"invalid..name"}}, {IPAddresses: []net.IP{{1, 2, 3}}}} {
		if _, err := LoadOrCreate(filepath.Join(t.TempDir(), "web"), options); err == nil {
			t.Fatalf("invalid options accepted: %+v", options)
		}
	}
}

func TestSymlinksAreRejected(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "web")
	if _, err := LoadOrCreate(dir, Options{}); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "linked-web")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(link, Options{}); err == nil {
		t.Fatal("symlinked directory accepted")
	}
	otherDir := filepath.Join(base, "other")
	if err := os.Mkdir(otherDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, FileName), filepath.Join(otherDir, FileName)); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(otherDir, Options{}); err == nil {
		t.Fatal("symlinked certificate accepted")
	}
}

func TestConcurrentFirstInitialization(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "web")
	const count = 20
	certificates := make([][]byte, count)
	errors := make([]error, count)
	var group sync.WaitGroup
	for index := range certificates {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			cert, err := LoadOrCreate(dir, Options{})
			errors[index] = err
			if len(cert.Certificate) > 0 {
				certificates[index] = cert.Certificate[0]
			}
		}(index)
	}
	group.Wait()
	for index := range certificates {
		if errors[index] != nil || len(certificates[index]) == 0 || !bytes.Equal(certificates[0], certificates[index]) {
			t.Fatalf("initialization %d differed: %v", index, errors[index])
		}
	}
}

func TestRenewExpiredAndChangedSANs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "web")
	original, err := LoadOrCreate(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, FileName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, keyPEM := pem.Decode(data)
	expired := *original.Leaf
	expired.NotBefore = time.Now().Add(-48 * time.Hour)
	expired.NotAfter = time.Now().Add(-24 * time.Hour)
	key := original.PrivateKey.(crypto.Signer)
	der, err := x509.CreateCertificate(rand.Reader, &expired, &expired, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	expiredPEM := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), keyPEM...)
	if err := os.WriteFile(path, expiredPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(dir, Options{}); err == nil {
		t.Fatal("expired certificate accepted without renewal")
	}
	options := Options{DNSNames: []string{"new.example"}, IPAddresses: []net.IP{net.ParseIP("2001:db8::1")}, Validity: 24 * time.Hour}
	renewed, err := Renew(dir, options)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"new.example", "2001:db8::1"} {
		if err := renewed.Leaf.VerifyHostname(name); err != nil {
			t.Errorf("renewed SAN %s: %v", name, err)
		}
	}
	if renewed.Leaf.VerifyHostname("localhost") == nil || bytes.Equal(original.Certificate[0], renewed.Certificate[0]) {
		t.Fatal("renewal retained old certificate or SAN")
	}
	if renewed.Leaf.NotAfter.Sub(renewed.Leaf.NotBefore) != 24*time.Hour+time.Minute {
		t.Fatal("renewed validity differs from requested validity")
	}
	if _, err := LoadOrCreate(dir, options); err != nil {
		t.Fatalf("cannot load renewed certificate: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("renewed permissions: %v, %v", info, err)
	}
}

func TestRenewRejectsInvalidMaterial(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "web")
	if _, err := Renew(dir, Options{}); err == nil {
		t.Fatal("missing directory accepted")
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("missing directory was created: %v", err)
	}
	if _, err := LoadOrCreate(dir, Options{}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, FileName)
	valid, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	other, err := generate(Options{DNSNames: []string{"other.example"}, Validity: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	certBlock, _ := pem.Decode(valid)
	_, otherKey := pem.Decode(other)
	tamperedCert := append([]byte(nil), certBlock.Bytes...)
	tamperedCert[len(tamperedCert)-1] ^= 1
	_, validKey := pem.Decode(valid)
	for name, data := range map[string][]byte{
		"broken":     []byte("broken"),
		"mismatched": append(pem.EncodeToMemory(certBlock), otherKey...),
		"signature":  append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tamperedCert}), validKey...),
		"trailing":   append(append([]byte(nil), valid...), []byte("junk")...),
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := Renew(dir, Options{}); err == nil {
				t.Fatal("invalid material accepted")
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("material changed: %v", err)
			}
		})
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Renew(dir, Options{}); err == nil {
		t.Fatal("missing certificate accepted")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("missing certificate was created: %v", err)
	}
	if err := os.WriteFile(path, valid, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Renew(dir, Options{}); err == nil {
		t.Fatal("insecure file accepted")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := Renew(dir, Options{}); err == nil {
		t.Fatal("insecure directory accepted")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(base, "link")
	if err := os.Symlink(dir, linkDir); err != nil {
		t.Fatal(err)
	}
	if _, err := Renew(linkDir, Options{}); err == nil {
		t.Fatal("symlinked directory accepted")
	}
	if _, err := Renew(linkDir+string(os.PathSeparator), Options{}); err == nil {
		t.Fatal("symlinked directory with trailing separator accepted")
	}
	if err := os.Rename(path, path+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".original", path); err != nil {
		t.Fatal(err)
	}
	if _, err := Renew(dir, Options{}); err == nil {
		t.Fatal("symlinked certificate accepted")
	}
	got, err := os.ReadFile(path + ".original")
	if err != nil || !bytes.Equal(got, valid) {
		t.Fatalf("symlink target changed: %v", err)
	}
}

func TestRenewAtomicReaders(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "web")
	if _, err := LoadOrCreate(dir, Options{}); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				result <- nil
				return
			default:
				if _, err := load(filepath.Join(dir, FileName), Options{DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}); err != nil {
					result <- err
					return
				}
			}
		}
	}()
	for index := 0; index < 20; index++ {
		if _, err := Renew(dir, Options{}); err != nil {
			close(stop)
			<-result
			t.Fatal(err)
		}
	}
	close(stop)
	if err := <-result; err != nil {
		t.Fatalf("reader observed invalid intermediate state: %v", err)
	}
}
