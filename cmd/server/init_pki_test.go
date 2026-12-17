package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"thetherian/internal/config"
	"thetherian/internal/db"
	"thetherian/internal/pki"
)

func TestInitializePKIOnNewDatabase(t *testing.T) {
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	settings := config.Config{AutoInitPKI: true, PKIDir: filepath.Join(dir, "pki"), ServerAddress: "agent.example", DatabaseType: "sqlite"}
	if err := initializePKI(settings, database); err != nil {
		t.Fatal(err)
	}
	ca, err := pki.Open(settings.PKIDir)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := ca.LoadServer()
	if err != nil {
		t.Fatal(err)
	}
	if err := cert.Leaf.VerifyHostname(settings.ServerAddress); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`CREATE TABLE existing (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if err := initializePKI(settings, database); err != nil {
		t.Fatal(err)
	}
	reloaded, err := ca.LoadServer()
	if err != nil || !bytes.Equal(cert.Certificate[0], reloaded.Certificate[0]) {
		t.Fatalf("existing certificate changed: %v", err)
	}
}

func TestInitializePKIRefusesExistingDataAndPartialPKI(t *testing.T) {
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.Exec(`CREATE TABLE existing (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	settings := config.Config{AutoInitPKI: true, PKIDir: filepath.Join(dir, "pki"), ServerAddress: "127.0.0.1", DatabaseType: "sqlite"}
	if err := initializePKI(settings, database); err == nil {
		t.Fatal("initialized PKI for existing database")
	}
	if _, err := os.Stat(settings.PKIDir); !os.IsNotExist(err) {
		t.Fatalf("unexpected PKI directory: %v", err)
	}
	if err := os.Mkdir(settings.PKIDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := initializePKI(settings, database); err != nil {
		t.Fatal(err)
	}
	if _, err := pki.Open(settings.PKIDir); err == nil {
		t.Fatal("partial PKI was silently replaced")
	}
}
