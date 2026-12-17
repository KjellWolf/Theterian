package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	WebHTTPAddr         string
	WebHTTPSAddr        string
	WebProxyHTTPAddr    string
	WebTLSDir           string
	WebTLSNames         []string
	AgentDeployAddr     string
	AgentConnectionAddr string
	DBPath              string
	MigrationsDir       string
	TLSCertFile         string
	TLSKeyFile          string
	AgentBinaryPath     string
	ServerAddress       string
	ServerName          string
	PKIDir              string
	BrowserOrigin       string
	BrowserOrigins      []string
	ShutdownTimeout     time.Duration
}

func Load() (Config, error) {
	shutdownSeconds, err := envInt("SHUTDOWN_TIMEOUT_SECONDS", 10)
	if err != nil {
		return Config{}, err
	}

	dbPath := env("DB_PATH", "/data/thetherian.db")
	origin := env("BROWSER_ORIGIN", "https://127.0.0.1")
	origins := []string{origin}
	if additional := os.Getenv("BROWSER_ORIGINS"); additional != "" {
		for _, value := range strings.Split(additional, ",") {
			origins = append(origins, strings.TrimSpace(value))
		}
	}
	return Config{
		WebHTTPAddr:         env("WEB_HTTP_ADDR", ":80"),
		WebHTTPSAddr:        env("WEB_HTTPS_ADDR", ":443"),
		WebProxyHTTPAddr:    env("WEB_PROXY_HTTP_ADDR", ""),
		WebTLSDir:           env("WEB_TLS_DIR", filepath.Join(filepath.Dir(dbPath), "webtls")),
		WebTLSNames:         strings.Split(env("WEB_TLS_NAMES", "localhost,127.0.0.1"), ","),
		AgentDeployAddr:     env("AGENT_DEPLOY_ADDR", ":44322"),
		AgentConnectionAddr: env("AGENT_CONNECTION_ADDR", ":44323"),
		DBPath:              dbPath,
		MigrationsDir:       env("MIGRATIONS_DIR", "./migrations"),
		TLSCertFile:         env("TLS_CERT_FILE", ""),
		TLSKeyFile:          env("TLS_KEY_FILE", ""),
		AgentBinaryPath:     env("AGENT_BINARY_PATH", "/usr/local/bin/thetherian-agent"),
		ServerAddress:       env("SERVER_ADDRESS", "127.0.0.1"),
		ServerName:          env("SERVER_NAME", "thetherian"),
		PKIDir:              env("PKI_DIR", "/data/pki"),
		BrowserOrigin:       origin,
		BrowserOrigins:      origins,
		ShutdownTimeout:     time.Duration(shutdownSeconds) * time.Second,
	}, nil
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func envInt(key string, fallback int) (int, error) {
	value := env(key, strconv.Itoa(fallback))
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", key)
	}
	return parsed, nil
}
