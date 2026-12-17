package main

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"thetherian/internal/pki"
)

func TestInitAndNoReset(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "private")
	export := filepath.Join(root, "ca.crt")
	args := []string{"-dir", dir, "-ca-export", export, "-dns", "server.example", "-ip", "192.0.2.1"}
	if err := run(args, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	authority, err := pki.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	server, err := authority.LoadServer()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"server.example", "192.0.2.1"} {
		if err := server.Leaf.VerifyHostname(name); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(export)
	if err != nil {
		t.Fatal(err)
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" || len(rest) != 0 {
		t.Fatal("export is not a single public certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !cert.IsCA {
		t.Fatal("export is not a CA certificate", err)
	}
	if err := run(args, &bytes.Buffer{}); err == nil {
		t.Fatal("reinitialization unexpectedly succeeded")
	}
	reexport := filepath.Join(root, "reexport.crt")
	if err := run([]string{"-dir", dir, "-ca-export", reexport, "-export-only"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	reexported, err := os.ReadFile(reexport)
	if err != nil || !bytes.Equal(data, reexported) {
		t.Fatalf("CA export changed: %v", err)
	}
	if err := run([]string{"-dir", dir, "-ca-export", filepath.Join(root, "other.crt"), "-dns", "server.example"}, &bytes.Buffer{}); err == nil {
		t.Fatal("existing PKI was replaced")
	}
	if _, err := pki.Open(dir); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidArgumentsDoNotInitialize(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "private")
	for _, args := range [][]string{
		{"-dir", dir, "-ca-export", filepath.Join(root, "ca.crt")},
		{"-dir", dir, "-ca-export", filepath.Join(root, "ca.crt"), "-ip", "not-an-ip"},
		{"-dir", dir, "-ca-export", filepath.Join(dir, "export.crt"), "-dns", "server.example"},
	} {
		if err := run(args, &bytes.Buffer{}); err == nil {
			t.Fatalf("accepted invalid arguments: %v", args)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("unexpected PKI directory: %v", err)
	}
}

func TestRenewServer(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "private")
	if err := run([]string{"-dir", dir, "-ca-export", filepath.Join(root, "ca.crt"), "-dns", "old.example"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(dir, "ca.pem")
	caBefore, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatal(err)
	}
	authority, err := pki.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	oldServer, err := authority.LoadServer()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-dir", dir, "-renew-server", "-dns", "new.example", "-dns", "other.example", "-ip", "192.0.2.2", "-ip", "2001:db8::1"}
	if err := run(args, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	caAfter, err := os.ReadFile(caPath)
	if err != nil || !bytes.Equal(caBefore, caAfter) {
		t.Fatalf("CA material changed: %v", err)
	}
	server, err := authority.LoadServer()
	if err != nil {
		t.Fatal(err)
	}
	if server.Leaf.SerialNumber.Cmp(oldServer.Leaf.SerialNumber) == 0 {
		t.Fatal("server certificate was not renewed")
	}
	if !reflect.DeepEqual(server.Leaf.DNSNames, []string{"new.example", "other.example"}) || len(server.Leaf.IPAddresses) != 2 || !server.Leaf.IPAddresses[0].Equal(net.ParseIP("192.0.2.2")) || !server.Leaf.IPAddresses[1].Equal(net.ParseIP("2001:db8::1")) {
		t.Fatalf("unexpected SANs: %v %v", server.Leaf.DNSNames, server.Leaf.IPAddresses)
	}
	if err := server.Leaf.VerifyHostname("old.example"); err == nil {
		t.Fatal("old SAN remained in renewed certificate")
	}
	caBlock, _ := pem.Decode(caBefore)
	caCert, err := x509.ParseCertificate(caBlock.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Leaf.CheckSignatureFrom(caCert); err != nil {
		t.Fatalf("renewed certificate not signed by original CA: %v", err)
	}
}

func TestRenewServerRejectsInvalidArguments(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "private")
	if err := run([]string{"-dir", dir, "-ca-export", filepath.Join(root, "ca.crt"), "-dns", "old.example"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	caBefore, _ := os.ReadFile(filepath.Join(dir, "ca.pem"))
	serverBefore, _ := os.ReadFile(filepath.Join(dir, "server.pem"))
	for _, args := range [][]string{
		{"-dir", dir, "-renew-server"},
		{"-dir", dir, "-renew-server", "-dns", "new.example", "-ca-export", filepath.Join(root, "new.crt")},
		{"-dir", dir, "-renew-server", "-dns", "new.example", "-ca-export="},
		{"-dir", dir, "-renew-server", "-dns", "new.example", "-export-only"},
		{"-dir", dir, "-renew-server", "-ip", "invalid"},
		{"-dir", dir, "-renew-server", "-dns", "bad name"},
		{"-dir", dir, "-renew-server", "-dns", "new.example", "extra"},
	} {
		if err := run(args, &bytes.Buffer{}); err == nil {
			t.Errorf("accepted invalid arguments: %v", args)
		}
	}
	for name, before := range map[string][]byte{"ca.pem": caBefore, "server.pem": serverBefore} {
		after, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !bytes.Equal(before, after) {
			t.Errorf("%s changed: %v", name, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "new.crt")); !os.IsNotExist(err) {
		t.Fatalf("unexpected export: %v", err)
	}
}

func TestRenewServerRejectsUnusableMaterial(t *testing.T) {
	for _, test := range []struct {
		name   string
		file   string
		change func(t *testing.T, path string)
	}{
		{"missing CA", "ca.pem", func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}},
		{"corrupt CA", "ca.pem", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
				t.Fatal(err)
			}
		}},
		{"insecure CA", "ca.pem", func(t *testing.T, path string) {
			if err := os.Chmod(path, 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"expired CA", "ca.pem", func(t *testing.T, path string) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			certBlock, rest := pem.Decode(data)
			keyBlock, _ := pem.Decode(rest)
			cert, err := x509.ParseCertificate(certBlock.Bytes)
			if err != nil {
				t.Fatal(err)
			}
			key, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
			if err != nil {
				t.Fatal(err)
			}
			cert.NotBefore = time.Now().Add(-2 * time.Hour)
			cert.NotAfter = time.Now().Add(-time.Hour)
			der, err := x509.CreateCertificate(rand.Reader, cert, cert, key.(crypto.Signer).Public(), key.(crypto.Signer))
			if err != nil {
				t.Fatal(err)
			}
			data = append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(keyBlock)...)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
		}},
		{"missing server", "server.pem", func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}},
		{"corrupt server", "server.pem", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
				t.Fatal(err)
			}
		}},
		{"insecure server", "server.pem", func(t *testing.T, path string) {
			if err := os.Chmod(path, 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"foreign server", "server.pem", func(t *testing.T, path string) {
			foreignDir := filepath.Join(t.TempDir(), "foreign")
			authority, err := pki.Init(foreignDir, 10*365*24*time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := authority.IssueServer([]string{"foreign.example"}, nil, 365*24*time.Hour); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(foreignDir, "server.pem"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
		}},
		{"symlink server", "server.pem", func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("missing", path); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "private")
			if err := run([]string{"-dir", dir, "-ca-export", filepath.Join(root, "ca.crt"), "-dns", "old.example"}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			test.change(t, filepath.Join(dir, test.file))
			before := make(map[string][]byte)
			for _, name := range []string{"ca.pem", "server.pem"} {
				before[name], _ = os.ReadFile(filepath.Join(dir, name))
			}
			if err := run([]string{"-dir", dir, "-renew-server", "-dns", "new.example"}, &bytes.Buffer{}); err == nil {
				t.Fatal("renewal unexpectedly succeeded")
			}
			for name, original := range before {
				after, _ := os.ReadFile(filepath.Join(dir, name))
				if !bytes.Equal(original, after) {
					t.Errorf("%s changed", name)
				}
			}
			if test.name == "symlink server" {
				info, err := os.Lstat(filepath.Join(dir, "server.pem"))
				if err != nil || info.Mode()&os.ModeSymlink == 0 {
					t.Fatalf("symlink was replaced: %v", err)
				}
			}
		})
	}
}

func TestRenewServerMissingDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	if err := run([]string{"-dir", dir, "-renew-server", "-dns", "new.example"}, &bytes.Buffer{}); err == nil {
		t.Fatal("renewal unexpectedly created a CA")
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("unexpected PKI directory: %v", err)
	}
}

func TestRenewExpiredServer(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "private")
	if err := run([]string{"-dir", dir, "-ca-export", filepath.Join(root, "ca.crt"), "-dns", "old.example"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	caData, err := os.ReadFile(filepath.Join(dir, "ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	certBlock, rest := pem.Decode(caData)
	keyBlock, _ := pem.Decode(rest)
	caCert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	caKey, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{}, NotBefore: time.Now().Add(-2 * time.Hour), NotAfter: time.Now().Add(-time.Hour), DNSNames: []string{"old.example"}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, caCert, serverKey.Public(), caKey.(crypto.Signer))
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(serverKey)
	if err != nil {
		t.Fatal(err)
	}
	serverData := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})...)
	if err := os.WriteFile(filepath.Join(dir, "server.pem"), serverData, 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-dir", dir, "-renew-server", "-dns", "new.example"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	authority, err := pki.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	server, err := authority.LoadServer()
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Leaf.VerifyHostname("new.example"); err != nil {
		t.Fatal(err)
	}
	caAfter, err := os.ReadFile(filepath.Join(dir, "ca.pem"))
	if err != nil || !bytes.Equal(caData, caAfter) {
		t.Fatalf("CA changed: %v", err)
	}
}
