package config

import (
	"fmt"
	"os"
)

// Config holds all configuration for factory-brain.
type Config struct {
	// Database
	PostgresURL string

	// Factory paths
	FactoryDataDir string
	FactoryGitDir  string

	// GitHub
	GitHubToken string
	GitHubUser  string

	// Claude CLI
	ClaudeBinary string

	// Kubernetes
	K8sNamespace string

	// LLM Router
	LLMRouterURL string

	// Archive Serve
	ArchiveServeURL string

	// Reports
	ReportsDir string

	// Server
	ListenAddr string

	// Execution
	DryRun bool
}

// Load reads configuration from environment variables with sensible defaults.
func Load() (*Config, error) {
	c := &Config{
		PostgresURL:    envOr("POSTGRES_URL", "postgres://factory:factory@100.64.199.73:5432/factory?sslmode=disable"),
		FactoryDataDir: envOr("FACTORY_DATA_DIR", "/srv/factory"),
		FactoryGitDir:  envOr("FACTORY_GIT_DIR", "/srv/factory/git"),
		GitHubToken:    os.Getenv("GITHUB_TOKEN"),
		GitHubUser:     envOr("GITHUB_USER", "timholm"),
		ClaudeBinary:   envOr("CLAUDE_BINARY", "claude"),
		K8sNamespace:   envOr("K8S_NAMESPACE", "factory"),
		LLMRouterURL:    envOr("LLM_ROUTER_URL", "http://100.64.199.73:8444"),
		ArchiveServeURL: envOr("ARCHIVE_SERVE_URL", "http://100.64.199.73:8445"),
		ReportsDir:      envOr("REPORTS_DIR", "/srv/factory/reports"),
		ListenAddr:     envOr("LISTEN_ADDR", ":9090"),
	}

	if c.GitHubToken == "" {
		// Try gh auth token as fallback
		c.GitHubToken = os.Getenv("GH_TOKEN")
	}

	return c, nil
}

// Validate checks that required config values are present.
func (c *Config) Validate() error {
	if c.PostgresURL == "" {
		return fmt.Errorf("POSTGRES_URL is required")
	}
	return nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
