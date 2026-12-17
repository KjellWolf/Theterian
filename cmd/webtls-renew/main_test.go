package main

import (
	"bytes"
	"errors"
	"flag"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thetherian/internal/webtls"
)

func TestRenewWithServerEnvironment(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "webtls")
	t.Setenv("DB_PATH", filepath.Join(base, "db"))
	t.Setenv("WEB_TLS_DIR", "")
	t.Setenv("WEB_TLS_NAMES", " Web.Example, 127.0.0.1,2001:0db8::1,web.example ")
	t.Setenv("BROWSER_ORIGIN", "https://[2001:db8::1]:8443")
	t.Setenv("BROWSER_ORIGINS", "https://proxy.example")
	t.Setenv("SHUTDOWN_TIMEOUT_SECONDS", "")
	if _, err := webtls.LoadOrCreate(dir, webtls.Options{}); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := run(nil, &output); err != nil {
		t.Fatal(err)
	}
	options := webtls.Options{DNSNames: []string{"web.example"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("2001:db8::1")}}
	cert, err := webtls.LoadOrCreate(dir, options)
	if err != nil {
		t.Fatalf("server configuration cannot load renewed certificate: %v", err)
	}
	if cert.Leaf.VerifyHostname("proxy.example") == nil {
		t.Fatal("proxy origin was included in direct web SANs")
	}
	if !strings.Contains(output.String(), "Restart") {
		t.Fatal("restart guidance missing")
	}
}

func TestRenewFlagsAndFailures(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "custom")
	t.Setenv("SHUTDOWN_TIMEOUT_SECONDS", "")
	t.Setenv("WEB_TLS_DIR", filepath.Join(base, "unused"))
	t.Setenv("WEB_TLS_NAMES", "environment.example")
	t.Setenv("BROWSER_ORIGIN", "https://environment.example")
	if _, err := webtls.LoadOrCreate(dir, webtls.Options{}); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	args := []string{"-dir", dir, "-names", "new.example,192.0.2.1", "-browser-origin", "https://direct.example:8443"}
	if err := run(args, &output); err != nil {
		t.Fatal(err)
	}
	options := webtls.Options{DNSNames: []string{"new.example", "direct.example"}, IPAddresses: []net.IP{net.ParseIP("192.0.2.1")}}
	if _, err := webtls.LoadOrCreate(dir, options); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, webtls.FileName)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][]string{
		{"-dir", dir, "-names", "bad..name"},
		{"-dir", dir, "-browser-origin", "://invalid"},
		{"-dir", dir, "-browser-origin", "http://valid.example"},
		{"-dir", dir, "-browser-origin", "https://valid.example/path"},
		{"-dir", dir, "unexpected"},
		{"-dir", filepath.Join(base, "missing")},
	} {
		if err := run(invalid, &output); err == nil {
			t.Fatalf("invalid arguments accepted: %q", invalid)
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, got) {
			t.Fatalf("certificate changed after invalid arguments: %v", err)
		}
	}
	output.Reset()
	if err := run([]string{"-help"}, &output); !errors.Is(err, flag.ErrHelp) || !strings.Contains(output.String(), "WEB_TLS_NAMES") {
		t.Fatalf("help missing: %v, %s", err, output.String())
	}
}
