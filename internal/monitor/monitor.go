// Package monitor provides continuous health monitoring for the factory pipeline.
// It checks K8s pods, Postgres, archive-serve, llm-router, build queue,
// idea-engine output, embedding progress, and disk usage. When problems are
// detected it attempts automatic remediation before escalating.
package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/timholm/factory-brain/internal/config"
)

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

// HealthCheck is the result of a single monitoring pass.
type HealthCheck struct {
	Timestamp    time.Time `json:"timestamp"`
	AllHealthy   bool      `json:"all_healthy"`
	Issues       []Issue   `json:"issues"`
	FixesApplied []Fix     `json:"fixes_applied"`
}

// Issue describes a single problem detected during a health check.
type Issue struct {
	Severity    string `json:"severity"`     // "critical", "warning", "info"
	Component   string `json:"component"`    // "postgres", "archive-serve", "llm-router", etc.
	Message     string `json:"message"`
	AutoFixable bool   `json:"auto_fixable"`
}

// Fix describes an auto-remediation attempt.
type Fix struct {
	Issue   Issue  `json:"issue"`
	Command string `json:"command"`
	Success bool   `json:"success"`
	Output  string `json:"output"`
}

// ---------------------------------------------------------------------------
// Interfaces for testing
// ---------------------------------------------------------------------------

// CommandRunner abstracts os/exec so we can mock kubectl / pg_isready calls.
type CommandRunner interface {
	Run(name string, args ...string) (string, error)
}

// HTTPDoer abstracts HTTP calls so we can inject fake responses.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// DBQuerier abstracts Postgres connectivity and queries.
// We intentionally avoid returning *sql.Row (which is hard to mock);
// instead QueryScalar scans a single value and returns it.
type DBQuerier interface {
	PingContext(ctx context.Context) error
	QueryScalar(ctx context.Context, dest interface{}, query string, args ...interface{}) error
	ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
}

// sqlDB wraps *sql.DB to satisfy DBQuerier.
type sqlDB struct{ db *sql.DB }

func NewDBQuerier(db *sql.DB) DBQuerier { return &sqlDB{db: db} }

func (s *sqlDB) PingContext(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *sqlDB) QueryScalar(ctx context.Context, dest interface{}, query string, args ...interface{}) error {
	return s.db.QueryRowContext(ctx, query, args...).Scan(dest)
}

func (s *sqlDB) ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	return s.db.ExecContext(ctx, query, args...)
}

// ---------------------------------------------------------------------------
// Default implementations
// ---------------------------------------------------------------------------

type execRunner struct{}

func (r *execRunner) Run(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return string(out), err
}

// ---------------------------------------------------------------------------
// Monitor
// ---------------------------------------------------------------------------

// Monitor runs periodic health checks against every factory component.
type Monitor struct {
	cfg    *config.Config
	http   HTTPDoer
	cmd    CommandRunner
	db     DBQuerier
	now    func() time.Time // injectable clock
	logger *log.Logger
}

// NewMonitor creates a Monitor wired to real implementations.
func NewMonitor(cfg *config.Config) *Monitor {
	return &Monitor{
		cfg:    cfg,
		http:   http.DefaultClient,
		cmd:    &execRunner{},
		now:    time.Now,
		logger: log.Default(),
	}
}

// WithHTTP replaces the HTTP client (useful for tests).
func (m *Monitor) WithHTTP(h HTTPDoer) *Monitor { m.http = h; return m }

// WithCmd replaces the command runner (useful for tests).
func (m *Monitor) WithCmd(c CommandRunner) *Monitor { m.cmd = c; return m }

// WithDB replaces the database handle (useful for tests).
func (m *Monitor) WithDB(d DBQuerier) *Monitor { m.db = d; return m }

// WithClock replaces the time source (useful for tests).
func (m *Monitor) WithClock(fn func() time.Time) *Monitor { m.now = fn; return m }

// WithLogger replaces the logger.
func (m *Monitor) WithLogger(l *log.Logger) *Monitor { m.logger = l; return m }

// ---------------------------------------------------------------------------
// Main loops
// ---------------------------------------------------------------------------

// RunLoop runs health checks forever, sleeping 5 minutes between passes.
// It respects context cancellation.
func (m *Monitor) RunLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	// Run immediately on start, then on every tick.
	m.runAndLog(ctx)

	for {
		select {
		case <-ctx.Done():
			m.logger.Println("[monitor] shutting down")
			return
		case <-ticker.C:
			m.runAndLog(ctx)
		}
	}
}

func (m *Monitor) runAndLog(ctx context.Context) {
	hc := m.RunOnce(ctx)
	if hc.AllHealthy {
		m.logger.Printf("[monitor] all healthy at %s", hc.Timestamp.Format(time.RFC3339))
		return
	}
	for _, iss := range hc.Issues {
		m.logger.Printf("[monitor] [%s] %s: %s (auto-fixable=%v)",
			iss.Severity, iss.Component, iss.Message, iss.AutoFixable)
	}
	for _, fix := range hc.FixesApplied {
		m.logger.Printf("[monitor] fix applied for %s: success=%v cmd=%q output=%q",
			fix.Issue.Component, fix.Success, fix.Command, fix.Output)
	}
}

// ---------------------------------------------------------------------------
// Single-pass check
// ---------------------------------------------------------------------------

// RunOnce executes every check once and attempts auto-fixes.
func (m *Monitor) RunOnce(ctx context.Context) *HealthCheck {
	hc := &HealthCheck{
		Timestamp: m.now(),
	}

	// Collect issues from every checker.
	checks := []func(context.Context) []Issue{
		m.checkPods,
		m.checkPostgres,
		m.checkArchiveServe,
		m.checkLLMRouter,
		m.checkBuildQueue,
		m.checkIdeaEngine,
		m.checkEmbeddings,
		m.checkDisk,
	}
	for _, fn := range checks {
		hc.Issues = append(hc.Issues, fn(ctx)...)
	}

	// Attempt auto-fixes (up to 2 attempts per issue).
	for _, iss := range hc.Issues {
		if !iss.AutoFixable {
			continue
		}
		for attempt := 0; attempt < 2; attempt++ {
			fix, err := m.AutoFix(&iss)
			if err != nil {
				fix = &Fix{Issue: iss, Command: "n/a", Success: false, Output: err.Error()}
			}
			hc.FixesApplied = append(hc.FixesApplied, *fix)
			if fix.Success {
				break
			}
			if attempt == 1 {
				m.logger.Printf("[monitor] auto-fix failed after 2 attempts for %s: %s — needs manual review",
					iss.Component, iss.Message)
			}
		}
	}

	hc.AllHealthy = len(hc.Issues) == 0
	return hc
}

// ---------------------------------------------------------------------------
// Individual checks
// ---------------------------------------------------------------------------

func (m *Monitor) checkPods(_ context.Context) []Issue {
	out, err := m.cmd.Run("kubectl", "get", "pods", "-n", m.cfg.K8sNamespace,
		"-o", "json", "--field-selector=status.phase!=Running,status.phase!=Succeeded")
	if err != nil {
		return []Issue{{
			Severity:    "critical",
			Component:   "k8s-pods",
			Message:     fmt.Sprintf("kubectl failed: %v: %s", err, truncate(out, 200)),
			AutoFixable: false,
		}}
	}
	type podList struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Status struct {
				Phase string `json:"phase"`
			} `json:"status"`
		} `json:"items"`
	}
	var pl podList
	if err := json.Unmarshal([]byte(out), &pl); err != nil {
		return []Issue{{
			Severity:    "warning",
			Component:   "k8s-pods",
			Message:     fmt.Sprintf("failed to parse pod list: %v", err),
			AutoFixable: false,
		}}
	}

	var issues []Issue
	for _, p := range pl.Items {
		issues = append(issues, Issue{
			Severity:    "critical",
			Component:   "k8s-pod:" + p.Metadata.Name,
			Message:     fmt.Sprintf("pod %s in phase %s", p.Metadata.Name, p.Status.Phase),
			AutoFixable: true,
		})
	}
	return issues
}

func (m *Monitor) checkPostgres(ctx context.Context) []Issue {
	// Fast path: if we have a DB handle, ping it directly.
	if m.db != nil {
		if err := m.db.PingContext(ctx); err != nil {
			return []Issue{{
				Severity:    "critical",
				Component:   "postgres",
				Message:     fmt.Sprintf("postgres ping failed: %v", err),
				AutoFixable: false,
			}}
		}
		return nil
	}

	// Fallback: pg_isready CLI.
	out, err := m.cmd.Run("pg_isready", "-h", extractHost(m.cfg.PostgresURL), "-p", extractPort(m.cfg.PostgresURL))
	if err != nil {
		return []Issue{{
			Severity:    "critical",
			Component:   "postgres",
			Message:     fmt.Sprintf("pg_isready failed: %v: %s", err, truncate(out, 200)),
			AutoFixable: false,
		}}
	}
	return nil
}

func (m *Monitor) checkArchiveServe(_ context.Context) []Issue {
	return m.checkHTTPHealth("archive-serve", m.cfg.ArchiveServeURL+"/health")
}

func (m *Monitor) checkLLMRouter(_ context.Context) []Issue {
	return m.checkHTTPHealth("llm-router", m.cfg.LLMRouterURL+"/health")
}

func (m *Monitor) checkHTTPHealth(component, url string) []Issue {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return []Issue{{Severity: "critical", Component: component, Message: err.Error()}}
	}
	req.Header.Set("User-Agent", "factory-brain-monitor/1.0")

	resp, err := m.http.Do(req)
	if err != nil {
		return []Issue{{
			Severity:    "critical",
			Component:   component,
			Message:     fmt.Sprintf("health check failed: %v", err),
			AutoFixable: true,
		}}
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body) //nolint:errcheck

	if resp.StatusCode != http.StatusOK {
		return []Issue{{
			Severity:    "critical",
			Component:   component,
			Message:     fmt.Sprintf("health check returned %d", resp.StatusCode),
			AutoFixable: true,
		}}
	}
	return nil
}

func (m *Monitor) checkBuildQueue(ctx context.Context) []Issue {
	if m.db == nil {
		return nil // can't check without DB
	}
	var lastShipped time.Time
	err := m.db.QueryScalar(ctx, &lastShipped,
		`SELECT COALESCE(MAX(updated_at), '1970-01-01') FROM builds WHERE status = 'shipped'`)
	if err != nil {
		return []Issue{{
			Severity:  "warning",
			Component: "build-queue",
			Message:   fmt.Sprintf("query failed: %v", err),
		}}
	}
	if m.now().Sub(lastShipped) > 2*time.Hour {
		return []Issue{{
			Severity:    "warning",
			Component:   "build-queue",
			Message:     fmt.Sprintf("no builds shipped since %s (>2h)", lastShipped.Format(time.RFC3339)),
			AutoFixable: true,
		}}
	}
	return nil
}

func (m *Monitor) checkIdeaEngine(ctx context.Context) []Issue {
	if m.db == nil {
		return nil
	}
	var lastCreated time.Time
	err := m.db.QueryScalar(ctx, &lastCreated,
		`SELECT COALESCE(MAX(created_at), '1970-01-01') FROM candidates`)
	if err != nil {
		return []Issue{{
			Severity:  "warning",
			Component: "idea-engine",
			Message:   fmt.Sprintf("query failed: %v", err),
		}}
	}
	if m.now().Sub(lastCreated) > 6*time.Hour {
		return []Issue{{
			Severity:    "warning",
			Component:   "idea-engine",
			Message:     fmt.Sprintf("no new candidates since %s (>6h)", lastCreated.Format(time.RFC3339)),
			AutoFixable: true,
		}}
	}
	return nil
}

func (m *Monitor) checkEmbeddings(ctx context.Context) []Issue {
	if m.db == nil {
		return nil
	}
	var count int64
	err := m.db.QueryScalar(ctx, &count,
		`SELECT count(*) FROM embeddings WHERE created_at > now() - interval '1 hour'`)
	if err != nil {
		return []Issue{{
			Severity:  "warning",
			Component: "embeddings",
			Message:   fmt.Sprintf("query failed: %v", err),
		}}
	}
	if count == 0 {
		return []Issue{{
			Severity:    "warning",
			Component:   "embeddings",
			Message:     "no new embeddings in the last hour",
			AutoFixable: false,
		}}
	}
	return nil
}

func (m *Monitor) checkDisk(_ context.Context) []Issue {
	out, err := m.cmd.Run("kubectl", "exec", "-n", m.cfg.K8sNamespace,
		"deploy/postgres", "--",
		"df", "-h", "/var/lib/postgresql/data")
	if err != nil {
		return []Issue{{
			Severity:  "info",
			Component: "postgres-disk",
			Message:   fmt.Sprintf("disk check failed: %v: %s", err, truncate(out, 200)),
		}}
	}

	// Parse df output — second line, fifth field is Use%.
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 2 {
		return nil
	}
	fields := strings.Fields(lines[1])
	if len(fields) < 5 {
		return nil
	}
	pctStr := strings.TrimSuffix(fields[4], "%")
	var pct int
	if _, err := fmt.Sscanf(pctStr, "%d", &pct); err != nil {
		return nil
	}
	if pct >= 90 {
		return []Issue{{
			Severity:    "critical",
			Component:   "postgres-disk",
			Message:     fmt.Sprintf("PVC usage at %d%%", pct),
			AutoFixable: false,
		}}
	} else if pct >= 75 {
		return []Issue{{
			Severity:    "warning",
			Component:   "postgres-disk",
			Message:     fmt.Sprintf("PVC usage at %d%%", pct),
			AutoFixable: false,
		}}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Auto-fix
// ---------------------------------------------------------------------------

// AutoFix attempts automatic remediation for a given issue.
func (m *Monitor) AutoFix(issue *Issue) (*Fix, error) {
	if !issue.AutoFixable {
		return &Fix{Issue: *issue, Command: "n/a", Success: false, Output: "not auto-fixable"}, nil
	}

	switch {
	case strings.HasPrefix(issue.Component, "k8s-pod:"):
		podName := strings.TrimPrefix(issue.Component, "k8s-pod:")
		cmd := fmt.Sprintf("kubectl delete pod -n %s %s", m.cfg.K8sNamespace, podName)
		out, err := m.cmd.Run("kubectl", "delete", "pod", "-n", m.cfg.K8sNamespace, podName)
		return &Fix{Issue: *issue, Command: cmd, Success: err == nil, Output: truncate(out, 500)}, nil

	case issue.Component == "build-queue":
		if m.db == nil {
			return &Fix{Issue: *issue, Command: "sql", Success: false, Output: "no db handle"}, nil
		}
		_, err := m.db.ExecContext(context.Background(),
			`UPDATE builds SET status = 'queued' WHERE status = 'building' AND updated_at < now() - interval '2 hours'`)
		success := err == nil
		msg := "reset stuck builds to queued"
		if err != nil {
			msg = err.Error()
		}
		return &Fix{Issue: *issue, Command: "UPDATE builds SET status='queued'", Success: success, Output: msg}, nil

	case issue.Component == "idea-engine":
		cmd := fmt.Sprintf("kubectl rollout restart deploy/idea-engine -n %s", m.cfg.K8sNamespace)
		out, err := m.cmd.Run("kubectl", "rollout", "restart", "deploy/idea-engine", "-n", m.cfg.K8sNamespace)
		return &Fix{Issue: *issue, Command: cmd, Success: err == nil, Output: truncate(out, 500)}, nil

	case issue.Component == "archive-serve":
		cmd := fmt.Sprintf("kubectl rollout restart deploy/archive-serve -n %s", m.cfg.K8sNamespace)
		out, err := m.cmd.Run("kubectl", "rollout", "restart", "deploy/archive-serve", "-n", m.cfg.K8sNamespace)
		return &Fix{Issue: *issue, Command: cmd, Success: err == nil, Output: truncate(out, 500)}, nil

	case issue.Component == "llm-router":
		cmd := fmt.Sprintf("kubectl rollout restart deploy/llm-router -n %s", m.cfg.K8sNamespace)
		out, err := m.cmd.Run("kubectl", "rollout", "restart", "deploy/llm-router", "-n", m.cfg.K8sNamespace)
		return &Fix{Issue: *issue, Command: cmd, Success: err == nil, Output: truncate(out, 500)}, nil

	case issue.Component == "postgres":
		// Kill long-running queries.
		if m.db == nil {
			return &Fix{Issue: *issue, Command: "sql", Success: false, Output: "no db handle"}, nil
		}
		_, err := m.db.ExecContext(context.Background(),
			`SELECT pg_terminate_backend(pid) FROM pg_stat_activity
			 WHERE state = 'active' AND query_start < now() - interval '10 minutes'
			   AND pid <> pg_backend_pid()`)
		success := err == nil
		msg := "terminated long-running queries"
		if err != nil {
			msg = err.Error()
		}
		return &Fix{Issue: *issue, Command: "pg_terminate_backend", Success: success, Output: msg}, nil

	default:
		return &Fix{Issue: *issue, Command: "n/a", Success: false, Output: "no auto-fix handler for " + issue.Component}, nil
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func truncate(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// extractHost pulls the hostname from a Postgres URL like
// postgres://user:pass@host:port/db?sslmode=disable
func extractHost(url string) string {
	// Strip scheme.
	after := url
	if idx := strings.Index(after, "://"); idx >= 0 {
		after = after[idx+3:]
	}
	// Strip user:pass@
	if idx := strings.LastIndex(after, "@"); idx >= 0 {
		after = after[idx+1:]
	}
	// Take host part before port or path.
	if idx := strings.Index(after, ":"); idx >= 0 {
		return after[:idx]
	}
	if idx := strings.Index(after, "/"); idx >= 0 {
		return after[:idx]
	}
	return after
}

// extractPort pulls the port from a Postgres URL.
func extractPort(url string) string {
	after := url
	if idx := strings.Index(after, "://"); idx >= 0 {
		after = after[idx+3:]
	}
	if idx := strings.LastIndex(after, "@"); idx >= 0 {
		after = after[idx+1:]
	}
	if idx := strings.Index(after, ":"); idx >= 0 {
		rest := after[idx+1:]
		if idx2 := strings.Index(rest, "/"); idx2 >= 0 {
			return rest[:idx2]
		}
		return rest
	}
	return "5432"
}
