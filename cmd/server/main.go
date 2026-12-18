package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	_ "time/tzdata"

	"thetherian/internal/auth"
	"thetherian/internal/config"
	"thetherian/internal/db"
	"thetherian/internal/http/api"
	"thetherian/internal/http/ui"
	"thetherian/internal/i18n"
	"thetherian/internal/library"
	"thetherian/internal/pki"
	"thetherian/internal/webtls"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	settings, err := config.Load()
	if err != nil {
		logger.Error("load configuration", "error", err)
		os.Exit(1)
	}

	var database *sql.DB
	if settings.DatabaseType == "postgres" {
		if os.Getenv("DATABASE_TYPE") == "" {
			for _, path := range []string{settings.DBPath, settings.LegacyDBPath} {
				if path == "" {
					continue
				}
				if _, statErr := os.Stat(path); statErr == nil {
					logger.Error("existing SQLite database detected; set DATABASE_TYPE=sqlite to keep using it or explicitly select postgres", "path", path)
					os.Exit(1)
				} else if !errors.Is(statErr, os.ErrNotExist) {
					logger.Error("check existing SQLite database", "error", statErr)
					os.Exit(1)
				}
			}
		}
		database, err = db.OpenPostgres(db.PostgresConfig{
			Host: settings.PostgresHost, Port: settings.PostgresPort, Database: settings.PostgresDatabase,
			User: settings.PostgresUser, Password: settings.PostgresPassword,
			SSLMode: settings.PostgresSSLMode, SSLRoot: settings.PostgresSSLRoot,
		})
	} else {
		if err := db.CheckLegacyLocation(settings.DBPath, settings.LegacyDBPath); err != nil {
			logger.Error("check database location", "error", err)
			os.Exit(1)
		}
		database, err = db.Open(settings.DBPath)
	}
	if err != nil {
		logger.Error("open database", "error", err)
		os.Exit(1)
	}
	defer database.Close()
	if err := initializePKI(settings, database); err != nil {
		logger.Error("initialize agent PKI", "error", err)
		os.Exit(1)
	}
	migrationsDir := settings.MigrationsDir
	if settings.DatabaseType == "postgres" {
		migrationsDir = filepath.Join(migrationsDir, "postgres")
	}
	if err := db.Migrate(context.Background(), database, migrationsDir); err != nil {
		logger.Error("run migrations", "error", err)
		os.Exit(1)
	}
	if created, err := library.NewStore(database).Seed(context.Background()); err != nil {
		logger.Error("seed library", "error", err)
	} else if created > 0 {
		logger.Info("library seeded", "modules", created)
	}

	if _, err := i18n.Default(); err != nil {
		logger.Error("load languages", "error", err)
		os.Exit(1)
	}

	ca, err := pki.Open(settings.PKIDir)
	if err != nil {
		logger.Error("load CA", "error", err)
		os.Exit(1)
	}
	certificate, err := ca.LoadServer()
	if err != nil {
		logger.Error("load server certificate", "error", err)
		os.Exit(1)
	}
	authentication, err := auth.NewWithOrigins(database, settings.BrowserOrigins)
	if err != nil {
		logger.Error("invalid browser origin", "error", err)
		os.Exit(1)
	}
	options, err := webTLSOptions(settings)
	if err != nil {
		logger.Error("invalid browser origin", "error", err)
		os.Exit(1)
	}
	webCertificate, err := webtls.LoadOrCreate(settings.WebTLSDir, options)
	if err != nil {
		logger.Error("load web TLS certificate", "error", err)
		os.Exit(1)
	}
	admin := http.NewServeMux()
	admin.Handle("GET /", ui.Handler(database))
	handler := api.New(database, settings.AgentBinaryPath, settings.ServerAddress, settings.AuditDir)
	handler.Register(admin)
	security, err := api.NewAgentSecurity(handler, ca)
	if err != nil {
		logger.Error("configure agent security", "error", err)
		os.Exit(1)
	}
	if err := security.SetEnrollmentCertificate(certificate); err != nil {
		logger.Error("configure enrollment certificate pin", "error", err)
		os.Exit(1)
	}
	security.RegisterAdmin(admin)
	webTLS := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{webCertificate}}
	enrollmentTLS := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{certificate}}
	agentTLS := security.AgentTLSConfig()
	agentTLS.Certificates = []tls.Certificate{certificate}
	servers := []*http.Server{
		{Addr: settings.WebHTTPSAddr, Handler: authentication.BrowserHandler(admin), TLSConfig: webTLS},
		{Addr: settings.AgentDeployAddr, Handler: security.EnrollmentHandler(), TLSConfig: enrollmentTLS},
		{Addr: settings.AgentConnectionAddr, Handler: security.AgentHandler(), TLSConfig: agentTLS},
	}
	if settings.WebProxyHTTPAddr != "" {
		servers = append(servers, &http.Server{Addr: settings.WebProxyHTTPAddr, Handler: authentication.ProxyBrowserHandler(admin)})
	}
	listeners := make([]net.Listener, 0, len(servers))
	for _, server := range servers {
		network, err := listenerNetwork(server.Addr)
		if err != nil {
			for _, open := range listeners {
				_ = open.Close()
			}
			logger.Error("listen", "address", server.Addr, "error", err)
			os.Exit(1)
		}
		listener, err := net.Listen(network, server.Addr)
		if err != nil {
			for _, open := range listeners {
				_ = open.Close()
			}
			logger.Error("listen", "address", server.Addr, "error", err)
			os.Exit(1)
		}
		listeners = append(listeners, listener)
	}
	serverErrors := make(chan error, len(servers))
	for index, server := range servers {
		listener := listeners[index]
		tlsConfig := server.TLSConfig
		go func() {
			servingListener := listener
			if tlsConfig != nil {
				servingListener = tls.NewListener(servingListener, tlsConfig)
			}
			if err := server.Serve(servingListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				serverErrors <- err
			}
		}()
		if tlsConfig != nil {
			logger.Info("TLS listener started", "address", listener.Addr().String())
		} else {
			logger.Info("proxy HTTP listener started", "address", listener.Addr().String())
		}
	}

	stopContext, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	select {
	case <-stopContext.Done():
	case err := <-serverErrors:
		logger.Error("server stopped", "error", err)
		stop()
	}

	shutdownContext, cancel := context.WithTimeout(context.Background(), settings.ShutdownTimeout)
	defer cancel()
	for _, server := range servers {
		if err := server.Shutdown(shutdownContext); err != nil {
			logger.Error("shutdown listener", "address", server.Addr, "error", err)
			_ = server.Close()
		}
	}
	for _, listener := range listeners {
		_ = listener.Close()
	}
}

func listenerNetwork(address string) (string, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return "", err
	}
	if host == "" {
		return "tcp4", nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return "tcp", nil
	}
	if ip.To4() != nil {
		return "tcp4", nil
	}
	return "tcp6", nil
}

func webTLSOptions(settings config.Config) (webtls.Options, error) {
	primaryOrigin, err := url.Parse(settings.BrowserOrigin)
	if err != nil {
		return webtls.Options{}, err
	}
	options := webtls.Options{}
	seen := make(map[string]bool)
	for _, value := range append(append([]string(nil), settings.WebTLSNames...), primaryOrigin.Hostname()) {
		name := strings.TrimSpace(value)
		if ip := net.ParseIP(name); ip != nil {
			name = ip.String()
			if !seen[name] {
				options.IPAddresses = append(options.IPAddresses, ip)
			}
		} else {
			name = strings.ToLower(name)
			if !seen[name] {
				options.DNSNames = append(options.DNSNames, name)
			}
		}
		seen[name] = true
	}
	return options, nil
}
