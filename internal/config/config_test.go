package config

import (
	"strings"
	"testing"
)

func TestDatabaseTypeFailsClosed(t *testing.T) {
	t.Setenv("DATABASE_TYPE", "")
	if settings, err := Load(); err != nil || settings.DatabaseType != "postgres" {
		t.Fatalf("postgres must be the default: %v", err)
	}
	for _, value := range []string{"invalid"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("DATABASE_TYPE", value)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), "DATABASE_TYPE") {
				t.Fatalf("unsupported backend must fail explicitly: %v", err)
			}
		})
	}
	t.Setenv("DATABASE_TYPE", "sqlite")
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_TYPE", "postgres")
	if settings, err := Load(); err != nil || settings.DatabaseType != "postgres" {
		t.Fatalf("postgres backend must be selectable: %v", err)
	}
}

func TestListenersDefaultToIPv4(t *testing.T) {
	for _, key := range []string{"WEB_HTTP_ADDR", "WEB_HTTPS_ADDR", "AGENT_DEPLOY_ADDR", "AGENT_CONNECTION_ADDR"} {
		t.Setenv(key, "")
	}

	settings, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if settings.WebHTTPAddr != "0.0.0.0:80" {
		t.Errorf("unexpected HTTP listener: %q", settings.WebHTTPAddr)
	}
	if settings.WebHTTPSAddr != "0.0.0.0:443" {
		t.Errorf("unexpected HTTPS listener: %q", settings.WebHTTPSAddr)
	}
	if settings.AgentDeployAddr != "0.0.0.0:44322" {
		t.Errorf("unexpected agent deployment listener: %q", settings.AgentDeployAddr)
	}
	if settings.AgentConnectionAddr != "0.0.0.0:44323" {
		t.Errorf("unexpected agent connection listener: %q", settings.AgentConnectionAddr)
	}
}
