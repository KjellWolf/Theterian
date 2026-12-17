package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"thetherian/internal/config"
	"thetherian/internal/pki"
)

func initializePKI(settings config.Config, database *sql.DB) error {
	if !settings.AutoInitPKI {
		return nil
	}
	if _, err := os.Lstat(settings.PKIDir); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect PKI directory: %w", err)
	}
	query := `SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%')`
	if settings.DatabaseType == "postgres" {
		query = `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_type = 'BASE TABLE')`
	}
	var hasTables bool
	if err := database.QueryRowContext(context.Background(), query).Scan(&hasTables); err != nil {
		return fmt.Errorf("inspect database before PKI initialization: %w", err)
	}
	if hasTables {
		return errors.New("PKI is missing for an existing database; restore it from backup")
	}
	var names []string
	var addresses []net.IP
	if ip := net.ParseIP(settings.ServerAddress); ip != nil {
		addresses = append(addresses, ip)
	} else {
		names = append(names, settings.ServerAddress)
	}
	if err := pki.ValidateServerSANs(names, addresses); err != nil {
		return fmt.Errorf("invalid SERVER_ADDRESS: %w", err)
	}
	authority, err := pki.Init(settings.PKIDir, 10*365*24*time.Hour)
	if err != nil {
		return fmt.Errorf("initialize PKI: %w", err)
	}
	if _, err := authority.IssueServer(names, addresses, 365*24*time.Hour); err != nil {
		return fmt.Errorf("issue agent server certificate; inspect PKI before retrying: %w", err)
	}
	return nil
}
