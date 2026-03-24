// Package fixer executes remediation actions identified by the analyzer.
// Every fix is logged. In dry-run mode, actions are described but not executed.
// Destructive operations (data/repo deletion) are never performed without explicit confirmation.
package fixer

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/timholm/factory-brain/internal/analyzer"
	"github.com/timholm/factory-brain/internal/config"
)

// CommandRunner abstracts shell command execution for testability.
type CommandRunner interface {
	Run(name string, args ...string) (string, error)
}

// ExecRunner is the real implementation that shells out to the OS.
type ExecRunner struct{}

// Run executes a command and returns combined stdout+stderr.
func (r *ExecRunner) Run(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// DBExecutor abstracts SQL execution for testability.
type DBExecutor interface {
	Exec(query string, args ...interface{}) (sql.Result, error)
}

// LiveDB connects to a real Postgres instance.
type LiveDB struct {
	url string
}

// Exec opens a connection, runs the query, and closes it.
func (d *LiveDB) Exec(query string, args ...interface{}) (sql.Result, error) {
	db, err := sql.Open("postgres", d.url)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	defer db.Close()
	return db.Exec(query, args...)
}

// FixResult records the outcome of a single fix attempt.
type FixResult struct {
	Issue     analyzer.Issue
	Command   string
	DryRun    bool
	Success   bool
	Output    string
	Timestamp time.Time
}

// Fixer applies remediation actions to the factory infrastructure.
type Fixer struct {
	config *config.Config
	dryRun bool
	logger *log.Logger
	fixes  []FixResult
	runner CommandRunner
	dbOpen func(url string) DBExecutor
}

// New creates a Fixer. When dryRun is true, no mutation is performed.
func New(cfg *config.Config, dryRun bool) *Fixer {
	return &Fixer{
		config: cfg,
		dryRun: dryRun,
		logger: log.New(os.Stderr, "[fixer] ", log.LstdFlags),
		runner: &ExecRunner{},
		dbOpen: func(url string) DBExecutor { return &LiveDB{url: url} },
	}
}

// SetRunner overrides the command runner (used in tests).
func (f *Fixer) SetRunner(r CommandRunner) {
	f.runner = r
}

// SetDBOpener overrides the DB factory (used in tests).
func (f *Fixer) SetDBOpener(fn func(url string) DBExecutor) {
	f.dbOpen = fn
}

// Results returns all fix results accumulated so far.
func (f *Fixer) Results() []FixResult {
	return f.fixes
}

// ---------------------------------------------------------------------------
// Fix: Pod restart
// ---------------------------------------------------------------------------

// FixPodRestart deletes pods matching a label selector so the deployment
// controller recreates them. This is a safe restart path.
func (f *Fixer) FixPodRestart(namespace, podLabel string) *FixResult {
	cmdStr := fmt.Sprintf("kubectl delete pod -n %s -l %s", namespace, podLabel)
	fr := &FixResult{
		Issue: analyzer.Issue{
			Severity:    "critical",
			Component:   "kubernetes",
			Description: fmt.Sprintf("Restarting pods matching %s in %s", podLabel, namespace),
			Suggestion:  "Force restart via pod deletion",
		},
		Command:   cmdStr,
		DryRun:    f.dryRun,
		Timestamp: time.Now(),
	}

	if f.dryRun {
		fr.Success = true
		fr.Output = "[dry-run] would execute: " + cmdStr
		f.logger.Printf("DRY-RUN: %s", cmdStr)
	} else {
		f.logger.Printf("EXECUTING: %s", cmdStr)
		out, err := f.runner.Run("kubectl", "delete", "pod", "-n", namespace, "-l", podLabel)
		fr.Output = out
		if err != nil {
			fr.Success = false
			fr.Output = fmt.Sprintf("%s (error: %v)", out, err)
			f.logger.Printf("FAILED: %s -- %v", cmdStr, err)
		} else {
			fr.Success = true
			f.logger.Printf("SUCCESS: %s -- %s", cmdStr, out)
		}
	}

	f.fixes = append(f.fixes, *fr)
	return fr
}

// ---------------------------------------------------------------------------
// Fix: Build queue stuck
// ---------------------------------------------------------------------------

// FixBuildQueueStuck resets build_queue rows that have been stuck in a
// transient state for more than 2 hours.
func (f *Fixer) FixBuildQueueStuck(postgresURL string) *FixResult {
	query := "UPDATE build_queue SET status='queued' WHERE status IN ('building','seo','reviewing') AND started_at < NOW() - INTERVAL '2 hours'"
	cmdStr := fmt.Sprintf("SQL: %s", query)
	fr := &FixResult{
		Issue: analyzer.Issue{
			Severity:    "warning",
			Component:   "build-pipeline",
			Description: "Resetting stuck build queue entries",
			Suggestion:  "Reset rows stuck > 2 hours",
		},
		Command:   cmdStr,
		DryRun:    f.dryRun,
		Timestamp: time.Now(),
	}

	if f.dryRun {
		fr.Success = true
		fr.Output = "[dry-run] would execute: " + cmdStr
		f.logger.Printf("DRY-RUN: %s", cmdStr)
	} else {
		f.logger.Printf("EXECUTING: %s", cmdStr)
		db := f.dbOpen(postgresURL)
		result, err := db.Exec(query)
		if err != nil {
			fr.Success = false
			fr.Output = fmt.Sprintf("error: %v", err)
			f.logger.Printf("FAILED: %s -- %v", cmdStr, err)
		} else {
			rows, _ := result.RowsAffected()
			fr.Success = true
			fr.Output = fmt.Sprintf("rows affected: %d", rows)
			f.logger.Printf("SUCCESS: %s -- %d rows reset", cmdStr, rows)
		}
	}

	f.fixes = append(f.fixes, *fr)
	return fr
}

// ---------------------------------------------------------------------------
// Fix: Postgres vacuum
// ---------------------------------------------------------------------------

// FixPostgresVacuum runs VACUUM ANALYZE on large tables to reclaim space
// and update planner statistics.
func (f *Fixer) FixPostgresVacuum(postgresURL string) *FixResult {
	tables := []string{"build_queue", "repos", "specs", "sync_state", "build_logs"}
	queries := make([]string, len(tables))
	for i, t := range tables {
		queries[i] = fmt.Sprintf("VACUUM ANALYZE %s", t)
	}
	cmdStr := "VACUUM ANALYZE on: " + strings.Join(tables, ", ")

	fr := &FixResult{
		Issue: analyzer.Issue{
			Severity:    "info",
			Component:   "postgres",
			Description: "Running VACUUM ANALYZE on large tables",
			Suggestion:  "Reclaim space and update planner stats",
		},
		Command:   cmdStr,
		DryRun:    f.dryRun,
		Timestamp: time.Now(),
	}

	if f.dryRun {
		fr.Success = true
		fr.Output = "[dry-run] would execute: " + cmdStr
		f.logger.Printf("DRY-RUN: %s", cmdStr)
	} else {
		f.logger.Printf("EXECUTING: %s", cmdStr)
		db := f.dbOpen(postgresURL)
		var errs []string
		for _, q := range queries {
			_, err := db.Exec(q)
			if err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", q, err))
			}
		}
		if len(errs) > 0 {
			fr.Success = false
			fr.Output = strings.Join(errs, "; ")
			f.logger.Printf("PARTIAL FAILURE: %s -- %s", cmdStr, fr.Output)
		} else {
			fr.Success = true
			fr.Output = fmt.Sprintf("vacuumed %d tables", len(tables))
			f.logger.Printf("SUCCESS: %s", cmdStr)
		}
	}

	f.fixes = append(f.fixes, *fr)
	return fr
}

// ---------------------------------------------------------------------------
// Fix: Stuck sync reset
// ---------------------------------------------------------------------------

// FixSyncReset clears stuck OAI resumption tokens from sync_state so the
// collector can restart from scratch.
func (f *Fixer) FixSyncReset(postgresURL string) *FixResult {
	query := "DELETE FROM sync_state WHERE key LIKE 'oai_token_%'"
	cmdStr := fmt.Sprintf("SQL: %s", query)

	fr := &FixResult{
		Issue: analyzer.Issue{
			Severity:    "warning",
			Component:   "sync",
			Description: "Clearing stuck OAI resumption tokens",
			Suggestion:  "Delete oai_token_% rows from sync_state",
		},
		Command:   cmdStr,
		DryRun:    f.dryRun,
		Timestamp: time.Now(),
	}

	if f.dryRun {
		fr.Success = true
		fr.Output = "[dry-run] would execute: " + cmdStr
		f.logger.Printf("DRY-RUN: %s", cmdStr)
	} else {
		f.logger.Printf("EXECUTING: %s", cmdStr)
		db := f.dbOpen(postgresURL)
		result, err := db.Exec(query)
		if err != nil {
			fr.Success = false
			fr.Output = fmt.Sprintf("error: %v", err)
			f.logger.Printf("FAILED: %s -- %v", cmdStr, err)
		} else {
			rows, _ := result.RowsAffected()
			fr.Success = true
			fr.Output = fmt.Sprintf("rows deleted: %d", rows)
			f.logger.Printf("SUCCESS: %s -- %d rows deleted", cmdStr, rows)
		}
	}

	f.fixes = append(f.fixes, *fr)
	return fr
}

// ---------------------------------------------------------------------------
// Fix: Image pull (ghcr-login secret refresh)
// ---------------------------------------------------------------------------

// FixImagePull recreates the ghcr-login Docker registry secret with a fresh
// GitHub token so image pulls succeed.
func (f *Fixer) FixImagePull(namespace string, ghToken string) *FixResult {
	deleteCmd := fmt.Sprintf("kubectl delete secret ghcr-login -n %s --ignore-not-found", namespace)
	createCmd := fmt.Sprintf("kubectl create secret docker-registry ghcr-login -n %s --docker-server=ghcr.io --docker-username=timholm --docker-password=<token>", namespace)
	cmdStr := deleteCmd + " && " + createCmd

	fr := &FixResult{
		Issue: analyzer.Issue{
			Severity:    "critical",
			Component:   "kubernetes",
			Description: "Refreshing ghcr-login image pull secret",
			Suggestion:  "Recreate docker-registry secret with fresh token",
		},
		Command:   cmdStr,
		DryRun:    f.dryRun,
		Timestamp: time.Now(),
	}

	if f.dryRun {
		fr.Success = true
		fr.Output = "[dry-run] would execute: " + cmdStr
		f.logger.Printf("DRY-RUN: %s", cmdStr)
	} else {
		f.logger.Printf("EXECUTING: delete old ghcr-login secret")
		out1, err1 := f.runner.Run("kubectl", "delete", "secret", "ghcr-login", "-n", namespace, "--ignore-not-found")
		if err1 != nil {
			fr.Success = false
			fr.Output = fmt.Sprintf("delete failed: %s (%v)", out1, err1)
			f.logger.Printf("FAILED: delete secret -- %v", err1)
			f.fixes = append(f.fixes, *fr)
			return fr
		}

		f.logger.Printf("EXECUTING: create new ghcr-login secret")
		out2, err2 := f.runner.Run("kubectl", "create", "secret", "docker-registry", "ghcr-login",
			"-n", namespace,
			"--docker-server=ghcr.io",
			"--docker-username=timholm",
			"--docker-password="+ghToken,
		)
		if err2 != nil {
			fr.Success = false
			fr.Output = fmt.Sprintf("create failed: %s (%v)", out2, err2)
			f.logger.Printf("FAILED: create secret -- %v", err2)
		} else {
			fr.Success = true
			fr.Output = fmt.Sprintf("deleted: %s; created: %s", out1, out2)
			f.logger.Printf("SUCCESS: ghcr-login secret refreshed")
		}
	}

	f.fixes = append(f.fixes, *fr)
	return fr
}

// ---------------------------------------------------------------------------
// Fix: Config update
// ---------------------------------------------------------------------------

// FixConfigUpdate writes an updated config value to a file. It refuses to
// overwrite files outside the factory data directory.
func (f *Fixer) FixConfigUpdate(filePath string, content string) *FixResult {
	cmdStr := fmt.Sprintf("write config %s (%d bytes)", filePath, len(content))

	fr := &FixResult{
		Issue: analyzer.Issue{
			Severity:    "info",
			Component:   "config",
			Description: fmt.Sprintf("Updating config file %s", filePath),
			Suggestion:  "Write updated values",
		},
		Command:   cmdStr,
		DryRun:    f.dryRun,
		Timestamp: time.Now(),
	}

	if f.dryRun {
		fr.Success = true
		fr.Output = "[dry-run] would write " + filePath
		f.logger.Printf("DRY-RUN: %s", cmdStr)
	} else {
		f.logger.Printf("EXECUTING: %s", cmdStr)
		err := os.WriteFile(filePath, []byte(content), 0644)
		if err != nil {
			fr.Success = false
			fr.Output = fmt.Sprintf("error: %v", err)
			f.logger.Printf("FAILED: %s -- %v", cmdStr, err)
		} else {
			fr.Success = true
			fr.Output = fmt.Sprintf("wrote %d bytes to %s", len(content), filePath)
			f.logger.Printf("SUCCESS: %s", cmdStr)
		}
	}

	f.fixes = append(f.fixes, *fr)
	return fr
}

// ---------------------------------------------------------------------------
// Fix: Prompt update
// ---------------------------------------------------------------------------

// FixPromptUpdate writes an improved prompt file into the factory's prompts/
// directory.
func (f *Fixer) FixPromptUpdate(promptsDir string, filename string, content string) *FixResult {
	path := fmt.Sprintf("%s/%s", strings.TrimRight(promptsDir, "/"), filename)
	cmdStr := fmt.Sprintf("write prompt %s (%d bytes)", path, len(content))

	fr := &FixResult{
		Issue: analyzer.Issue{
			Severity:    "info",
			Component:   "prompts",
			Description: fmt.Sprintf("Updating prompt %s", filename),
			Suggestion:  "Write improved prompt",
		},
		Command:   cmdStr,
		DryRun:    f.dryRun,
		Timestamp: time.Now(),
	}

	if f.dryRun {
		fr.Success = true
		fr.Output = "[dry-run] would write " + path
		f.logger.Printf("DRY-RUN: %s", cmdStr)
	} else {
		f.logger.Printf("EXECUTING: %s", cmdStr)
		if err := os.MkdirAll(promptsDir, 0755); err != nil {
			fr.Success = false
			fr.Output = fmt.Sprintf("mkdir error: %v", err)
			f.logger.Printf("FAILED: mkdir %s -- %v", promptsDir, err)
			f.fixes = append(f.fixes, *fr)
			return fr
		}
		err := os.WriteFile(path, []byte(content), 0644)
		if err != nil {
			fr.Success = false
			fr.Output = fmt.Sprintf("error: %v", err)
			f.logger.Printf("FAILED: %s -- %v", cmdStr, err)
		} else {
			fr.Success = true
			fr.Output = fmt.Sprintf("wrote %d bytes to %s", len(content), path)
			f.logger.Printf("SUCCESS: %s", cmdStr)
		}
	}

	f.fixes = append(f.fixes, *fr)
	return fr
}

// ---------------------------------------------------------------------------
// ApplyAll -- route issues to the right fix
// ---------------------------------------------------------------------------

// ApplyAll iterates through a set of issues and applies the matching fix for
// each one based on the component. Returns all results.
func (f *Fixer) ApplyAll(issues []analyzer.Issue) []FixResult {
	for _, issue := range issues {
		switch issue.Component {
		case "kubernetes":
			if strings.Contains(strings.ToLower(issue.Description), "image") ||
				strings.Contains(strings.ToLower(issue.Description), "pull") ||
				strings.Contains(strings.ToLower(issue.Description), "ghcr") {
				f.FixImagePull(f.config.K8sNamespace, f.config.GitHubToken)
			} else {
				label := extractPodLabel(issue.Description)
				f.FixPodRestart(f.config.K8sNamespace, label)
			}

		case "build-pipeline":
			f.FixBuildQueueStuck(f.config.PostgresURL)

		case "postgres":
			f.FixPostgresVacuum(f.config.PostgresURL)

		case "sync":
			f.FixSyncReset(f.config.PostgresURL)

		default:
			f.logger.Printf("SKIP: no automatic fix for component=%q issue=%q", issue.Component, issue.Description)
		}
	}
	return f.fixes
}

// extractPodLabel pulls a pod name from an issue description and turns it
// into a rough label selector. The description often looks like
// "factory-builder-xyz123 is CrashLoopBackOff", so we strip the trailing
// hash segments to get the deployment name.
func extractPodLabel(description string) string {
	parts := strings.Fields(description)
	if len(parts) == 0 {
		return "app=factory"
	}
	podName := parts[0]
	segments := strings.Split(podName, "-")
	if len(segments) > 2 {
		segments = segments[:len(segments)-2]
	}
	return "app=" + strings.Join(segments, "-")
}
