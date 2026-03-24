package fixer

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timholm/factory-brain/internal/analyzer"
	"github.com/timholm/factory-brain/internal/config"
)

// ---------------------------------------------------------------------------
// Mock command runner
// ---------------------------------------------------------------------------

type mockRunner struct {
	calls []runCall
	// responses maps "name arg1 arg2" -> (output, error)
	responses map[string]mockResponse
	// defaultOK returns this for any unmatched call
	defaultOK bool
}

type runCall struct {
	Name string
	Args []string
}

type mockResponse struct {
	Output string
	Err    error
}

func newMockRunner() *mockRunner {
	return &mockRunner{
		responses: make(map[string]mockResponse),
		defaultOK: true,
	}
}

func (m *mockRunner) On(name string, args ...string) *mockRunner {
	key := name + " " + strings.Join(args, " ")
	m.responses[key] = mockResponse{Output: "ok", Err: nil}
	return m
}

func (m *mockRunner) OnFail(name string, args ...string) *mockRunner {
	key := name + " " + strings.Join(args, " ")
	m.responses[key] = mockResponse{Output: "fail", Err: fmt.Errorf("command failed")}
	return m
}

func (m *mockRunner) Run(name string, args ...string) (string, error) {
	m.calls = append(m.calls, runCall{Name: name, Args: args})
	key := name + " " + strings.Join(args, " ")
	if resp, ok := m.responses[key]; ok {
		return resp.Output, resp.Err
	}
	if m.defaultOK {
		return "ok", nil
	}
	return "", fmt.Errorf("unexpected command: %s", key)
}

func (m *mockRunner) callCount() int {
	return len(m.calls)
}

// ---------------------------------------------------------------------------
// Mock DB executor
// ---------------------------------------------------------------------------

type mockDBResult struct {
	rowsAffected int64
}

func (r *mockDBResult) LastInsertId() (int64, error) { return 0, nil }
func (r *mockDBResult) RowsAffected() (int64, error) { return r.rowsAffected, nil }

type mockDB struct {
	queries []string
	result  sql.Result
	err     error
}

func newMockDB(rowsAffected int64) *mockDB {
	return &mockDB{
		result: &mockDBResult{rowsAffected: rowsAffected},
	}
}

func newMockDBErr(err error) *mockDB {
	return &mockDB{err: err}
}

func (m *mockDB) Exec(query string, args ...interface{}) (sql.Result, error) {
	m.queries = append(m.queries, query)
	return m.result, m.err
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func testConfig() *config.Config {
	return &config.Config{
		PostgresURL:  "postgres://test:test@localhost/test",
		K8sNamespace: "factory",
		GitHubToken:  "ghp_test_token",
	}
}

func newTestFixer(dryRun bool, runner CommandRunner, db *mockDB) *Fixer {
	f := New(testConfig(), dryRun)
	if runner != nil {
		f.SetRunner(runner)
	}
	if db != nil {
		f.SetDBOpener(func(url string) DBExecutor { return db })
	}
	return f
}

// ---------------------------------------------------------------------------
// Tests: FixPodRestart
// ---------------------------------------------------------------------------

func TestFixPodRestart_DryRun(t *testing.T) {
	runner := newMockRunner()
	f := newTestFixer(true, runner, nil)

	result := f.FixPodRestart("factory", "app=builder")

	if !result.DryRun {
		t.Error("expected DryRun=true")
	}
	if !result.Success {
		t.Error("expected Success=true in dry-run")
	}
	if !strings.Contains(result.Output, "[dry-run]") {
		t.Errorf("expected dry-run marker in output, got: %s", result.Output)
	}
	if runner.callCount() != 0 {
		t.Errorf("expected no commands in dry-run, got %d", runner.callCount())
	}
	if len(f.Results()) != 1 {
		t.Errorf("expected 1 result recorded, got %d", len(f.Results()))
	}
}

func TestFixPodRestart_Execute(t *testing.T) {
	runner := newMockRunner()
	f := newTestFixer(false, runner, nil)

	result := f.FixPodRestart("factory", "app=builder")

	if result.DryRun {
		t.Error("expected DryRun=false")
	}
	if !result.Success {
		t.Error("expected Success=true")
	}
	if runner.callCount() != 1 {
		t.Fatalf("expected 1 command, got %d", runner.callCount())
	}
	call := runner.calls[0]
	if call.Name != "kubectl" {
		t.Errorf("expected kubectl, got %s", call.Name)
	}
	if !strings.Contains(strings.Join(call.Args, " "), "app=builder") {
		t.Errorf("expected label in args, got %v", call.Args)
	}
}

func TestFixPodRestart_Failure(t *testing.T) {
	runner := newMockRunner()
	runner.defaultOK = false
	runner.OnFail("kubectl", "delete", "pod", "-n", "factory", "-l", "app=builder")
	f := newTestFixer(false, runner, nil)

	result := f.FixPodRestart("factory", "app=builder")

	if result.Success {
		t.Error("expected Success=false on command failure")
	}
	if !strings.Contains(result.Output, "error") {
		t.Errorf("expected error in output, got: %s", result.Output)
	}
}

// ---------------------------------------------------------------------------
// Tests: FixBuildQueueStuck
// ---------------------------------------------------------------------------

func TestFixBuildQueueStuck_DryRun(t *testing.T) {
	db := newMockDB(0)
	f := newTestFixer(true, nil, db)

	result := f.FixBuildQueueStuck("postgres://test")

	if !result.DryRun || !result.Success {
		t.Error("dry-run should succeed without DB call")
	}
	if len(db.queries) != 0 {
		t.Errorf("expected no DB queries in dry-run, got %d", len(db.queries))
	}
}

func TestFixBuildQueueStuck_Execute(t *testing.T) {
	db := newMockDB(3)
	f := newTestFixer(false, nil, db)

	result := f.FixBuildQueueStuck("postgres://test")

	if !result.Success {
		t.Errorf("expected success, got: %s", result.Output)
	}
	if !strings.Contains(result.Output, "3") {
		t.Errorf("expected rows affected=3, got: %s", result.Output)
	}
	if len(db.queries) != 1 {
		t.Fatalf("expected 1 query, got %d", len(db.queries))
	}
	if !strings.Contains(db.queries[0], "UPDATE build_queue") {
		t.Errorf("unexpected query: %s", db.queries[0])
	}
}

func TestFixBuildQueueStuck_DBError(t *testing.T) {
	db := newMockDBErr(fmt.Errorf("connection refused"))
	f := newTestFixer(false, nil, db)

	result := f.FixBuildQueueStuck("postgres://test")

	if result.Success {
		t.Error("expected failure on DB error")
	}
	if !strings.Contains(result.Output, "connection refused") {
		t.Errorf("expected error message, got: %s", result.Output)
	}
}

// ---------------------------------------------------------------------------
// Tests: FixPostgresVacuum
// ---------------------------------------------------------------------------

func TestFixPostgresVacuum_DryRun(t *testing.T) {
	db := newMockDB(0)
	f := newTestFixer(true, nil, db)

	result := f.FixPostgresVacuum("postgres://test")

	if !result.DryRun || !result.Success {
		t.Error("dry-run should succeed")
	}
	if !strings.Contains(result.Output, "[dry-run]") {
		t.Errorf("expected dry-run marker, got: %s", result.Output)
	}
}

func TestFixPostgresVacuum_Execute(t *testing.T) {
	db := newMockDB(0)
	f := newTestFixer(false, nil, db)

	result := f.FixPostgresVacuum("postgres://test")

	if !result.Success {
		t.Errorf("expected success, got: %s", result.Output)
	}
	// Should vacuum 5 tables
	if len(db.queries) != 5 {
		t.Errorf("expected 5 VACUUM queries, got %d", len(db.queries))
	}
	for _, q := range db.queries {
		if !strings.HasPrefix(q, "VACUUM ANALYZE") {
			t.Errorf("unexpected query: %s", q)
		}
	}
}

func TestFixPostgresVacuum_PartialFailure(t *testing.T) {
	db := newMockDBErr(fmt.Errorf("permission denied"))
	f := newTestFixer(false, nil, db)

	result := f.FixPostgresVacuum("postgres://test")

	if result.Success {
		t.Error("expected failure on partial error")
	}
	if !strings.Contains(result.Output, "permission denied") {
		t.Errorf("expected error details, got: %s", result.Output)
	}
}

// ---------------------------------------------------------------------------
// Tests: FixSyncReset
// ---------------------------------------------------------------------------

func TestFixSyncReset_DryRun(t *testing.T) {
	db := newMockDB(0)
	f := newTestFixer(true, nil, db)

	result := f.FixSyncReset("postgres://test")

	if !result.DryRun || !result.Success {
		t.Error("dry-run should succeed")
	}
}

func TestFixSyncReset_Execute(t *testing.T) {
	db := newMockDB(7)
	f := newTestFixer(false, nil, db)

	result := f.FixSyncReset("postgres://test")

	if !result.Success {
		t.Errorf("expected success, got: %s", result.Output)
	}
	if !strings.Contains(result.Output, "7") {
		t.Errorf("expected 7 rows deleted, got: %s", result.Output)
	}
	if len(db.queries) != 1 {
		t.Fatalf("expected 1 query, got %d", len(db.queries))
	}
	if !strings.Contains(db.queries[0], "oai_token_") {
		t.Errorf("expected oai_token query, got: %s", db.queries[0])
	}
}

// ---------------------------------------------------------------------------
// Tests: FixImagePull
// ---------------------------------------------------------------------------

func TestFixImagePull_DryRun(t *testing.T) {
	runner := newMockRunner()
	f := newTestFixer(true, runner, nil)

	result := f.FixImagePull("factory", "ghp_test")

	if !result.DryRun || !result.Success {
		t.Error("dry-run should succeed")
	}
	if runner.callCount() != 0 {
		t.Errorf("expected no commands in dry-run, got %d", runner.callCount())
	}
}

func TestFixImagePull_Execute(t *testing.T) {
	runner := newMockRunner()
	f := newTestFixer(false, runner, nil)

	result := f.FixImagePull("factory", "ghp_test")

	if !result.Success {
		t.Errorf("expected success, got: %s", result.Output)
	}
	// Should have 2 kubectl calls: delete + create
	if runner.callCount() != 2 {
		t.Fatalf("expected 2 commands, got %d", runner.callCount())
	}
	if runner.calls[0].Name != "kubectl" || runner.calls[0].Args[0] != "delete" {
		t.Errorf("first call should be kubectl delete, got: %v", runner.calls[0])
	}
	if runner.calls[1].Name != "kubectl" || runner.calls[1].Args[0] != "create" {
		t.Errorf("second call should be kubectl create, got: %v", runner.calls[1])
	}
}

func TestFixImagePull_DeleteFails(t *testing.T) {
	runner := newMockRunner()
	runner.defaultOK = false
	runner.OnFail("kubectl", "delete", "secret", "ghcr-login", "-n", "factory", "--ignore-not-found")
	f := newTestFixer(false, runner, nil)

	result := f.FixImagePull("factory", "ghp_test")

	if result.Success {
		t.Error("expected failure when delete fails")
	}
	// Should NOT attempt create
	if runner.callCount() != 1 {
		t.Errorf("expected 1 command (only delete), got %d", runner.callCount())
	}
}

// ---------------------------------------------------------------------------
// Tests: FixConfigUpdate
// ---------------------------------------------------------------------------

func TestFixConfigUpdate_DryRun(t *testing.T) {
	f := newTestFixer(true, nil, nil)
	result := f.FixConfigUpdate("/tmp/test.yaml", "key: value")

	if !result.DryRun || !result.Success {
		t.Error("dry-run should succeed")
	}
	if !strings.Contains(result.Output, "[dry-run]") {
		t.Errorf("expected dry-run marker, got: %s", result.Output)
	}
}

func TestFixConfigUpdate_Execute(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), "config.yaml")
	f := newTestFixer(false, nil, nil)

	result := f.FixConfigUpdate(tmpFile, "replicas: 3\n")

	if !result.Success {
		t.Errorf("expected success, got: %s", result.Output)
	}
	data, err := os.ReadFile(tmpFile)
	if err != nil {
		t.Fatalf("failed to read written file: %v", err)
	}
	if string(data) != "replicas: 3\n" {
		t.Errorf("unexpected file content: %s", string(data))
	}
}

// ---------------------------------------------------------------------------
// Tests: FixPromptUpdate
// ---------------------------------------------------------------------------

func TestFixPromptUpdate_DryRun(t *testing.T) {
	f := newTestFixer(true, nil, nil)
	result := f.FixPromptUpdate("/tmp/prompts", "build.md", "# Build prompt")

	if !result.DryRun || !result.Success {
		t.Error("dry-run should succeed")
	}
}

func TestFixPromptUpdate_Execute(t *testing.T) {
	tmpDir := filepath.Join(t.TempDir(), "prompts")
	f := newTestFixer(false, nil, nil)

	result := f.FixPromptUpdate(tmpDir, "review.md", "# Review prompt\nBe thorough.")

	if !result.Success {
		t.Errorf("expected success, got: %s", result.Output)
	}
	path := filepath.Join(tmpDir, "review.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read prompt file: %v", err)
	}
	if !strings.Contains(string(data), "Be thorough.") {
		t.Errorf("unexpected content: %s", string(data))
	}
}

// ---------------------------------------------------------------------------
// Tests: ApplyAll routing
// ---------------------------------------------------------------------------

func TestApplyAll_RoutesIssues(t *testing.T) {
	runner := newMockRunner()
	db := newMockDB(1)
	f := newTestFixer(true, runner, db) // dry-run to avoid side effects

	issues := []analyzer.Issue{
		{Severity: "critical", Component: "kubernetes", Description: "factory-builder-abc123-xyz is CrashLoopBackOff"},
		{Severity: "warning", Component: "build-pipeline", Description: "Stuck builds detected"},
		{Severity: "info", Component: "postgres", Description: "Bloated tables"},
		{Severity: "warning", Component: "sync", Description: "OAI tokens stuck"},
		{Severity: "critical", Component: "kubernetes", Description: "Image pull error on ghcr.io"},
		{Severity: "info", Component: "unknown-component", Description: "Something else"},
	}

	results := f.ApplyAll(issues)

	// 5 issues should produce fixes (unknown-component is skipped)
	if len(results) != 5 {
		t.Errorf("expected 5 fix results, got %d", len(results))
		for i, r := range results {
			t.Logf("  result[%d]: component=%s desc=%q", i, r.Issue.Component, r.Issue.Description)
		}
	}

	// All should be dry-run successes
	for i, r := range results {
		if !r.DryRun {
			t.Errorf("result[%d] should be dry-run", i)
		}
		if !r.Success {
			t.Errorf("result[%d] should succeed in dry-run", i)
		}
	}
}

func TestApplyAll_ImagePullRouting(t *testing.T) {
	runner := newMockRunner()
	db := newMockDB(0)
	f := newTestFixer(true, runner, db)

	issues := []analyzer.Issue{
		{Severity: "critical", Component: "kubernetes", Description: "image pull backoff on factory-builder"},
	}

	results := f.ApplyAll(issues)
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if !strings.Contains(results[0].Issue.Description, "ghcr-login") {
		t.Errorf("expected image pull fix, got: %s", results[0].Issue.Description)
	}
}

// ---------------------------------------------------------------------------
// Tests: extractPodLabel
// ---------------------------------------------------------------------------

func TestExtractPodLabel(t *testing.T) {
	tests := []struct {
		desc string
		want string
	}{
		{"factory-builder-abc123-xyz is CrashLoopBackOff", "app=factory-builder"},
		{"nginx-abc-def is Error", "app=nginx"},
		{"single", "app=single"},
		{"", "app=factory"},
	}
	for _, tt := range tests {
		got := extractPodLabel(tt.desc)
		if got != tt.want {
			t.Errorf("extractPodLabel(%q) = %q, want %q", tt.desc, got, tt.want)
		}
	}
}

// ---------------------------------------------------------------------------
// Tests: Results accumulation
// ---------------------------------------------------------------------------

func TestResults_Accumulate(t *testing.T) {
	f := newTestFixer(true, newMockRunner(), newMockDB(0))

	f.FixPodRestart("factory", "app=test")
	f.FixBuildQueueStuck("postgres://test")
	f.FixSyncReset("postgres://test")

	if len(f.Results()) != 3 {
		t.Errorf("expected 3 accumulated results, got %d", len(f.Results()))
	}
}
