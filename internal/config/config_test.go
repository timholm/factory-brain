package config

import (
	"os"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	// Clear env vars that might override defaults
	envVars := []string{"POSTGRES_URL", "FACTORY_DATA_DIR", "FACTORY_GIT_DIR", "K8S_NAMESPACE", "LLM_ROUTER_URL", "REPORTS_DIR", "LISTEN_ADDR"}
	for _, v := range envVars {
		os.Unsetenv(v)
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}

	if cfg.K8sNamespace != "factory" {
		t.Errorf("expected K8sNamespace=factory, got %s", cfg.K8sNamespace)
	}
	if cfg.ClaudeBinary != "claude" {
		t.Errorf("expected ClaudeBinary=claude, got %s", cfg.ClaudeBinary)
	}
	if cfg.ListenAddr != ":9090" {
		t.Errorf("expected ListenAddr=:9090, got %s", cfg.ListenAddr)
	}
	if cfg.FactoryDataDir != "/srv/factory" {
		t.Errorf("expected FactoryDataDir=/srv/factory, got %s", cfg.FactoryDataDir)
	}
}

func TestLoadFromEnv(t *testing.T) {
	os.Setenv("K8S_NAMESPACE", "test-ns")
	os.Setenv("LISTEN_ADDR", ":8080")
	defer os.Unsetenv("K8S_NAMESPACE")
	defer os.Unsetenv("LISTEN_ADDR")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}

	if cfg.K8sNamespace != "test-ns" {
		t.Errorf("expected K8sNamespace=test-ns, got %s", cfg.K8sNamespace)
	}
	if cfg.ListenAddr != ":8080" {
		t.Errorf("expected ListenAddr=:8080, got %s", cfg.ListenAddr)
	}
}

func TestValidate(t *testing.T) {
	cfg := &Config{PostgresURL: ""}
	if err := cfg.Validate(); err == nil {
		t.Error("expected error for empty PostgresURL")
	}

	cfg.PostgresURL = "postgres://localhost/test"
	if err := cfg.Validate(); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}
