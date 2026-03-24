package improver

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

// mockClaudeClient returns canned responses for testing.
type mockClaudeClient struct {
	response string
	err      error
	calls    int
}

func (m *mockClaudeClient) Complete(_, _ string) (string, error) {
	m.calls++
	return m.response, m.err
}

// testRecord is a build row for test setup.
type testRecord struct {
	repo     string
	status   string
	errorLog string
}

// createTestDB sets up a temporary SQLite database with the builds table.
func createTestDB(t *testing.T, records []testRecord) string {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "factory.db")

	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	_, err = db.Exec(`
		CREATE TABLE builds (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			repo_name TEXT NOT NULL,
			status TEXT NOT NULL,
			error_log TEXT DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)
	`)
	if err != nil {
		t.Fatalf("create table: %v", err)
	}

	for _, r := range records {
		_, err := db.Exec(
			"INSERT INTO builds (repo_name, status, error_log) VALUES (?, ?, ?)",
			r.repo, r.status, r.errorLog,
		)
		if err != nil {
			t.Fatalf("insert: %v", err)
		}
	}
	return dbPath
}

// ---------------------------------------------------------------------------
// categorizeError
// ---------------------------------------------------------------------------

func TestCategorizeError(t *testing.T) {
	tests := []struct {
		name     string
		errorLog string
		want     string
	}{
		{
			name:     "test failure",
			errorLog: "--- FAIL: TestMain (0.00s)\n    expected 5, got 3",
			want:     "test_failure",
		},
		{
			name:     "compilation error",
			errorLog: "./main.go:15:2: undefined: FooBar\n./main.go:20:5: syntax error: unexpected }",
			want:     "compilation",
		},
		{
			name:     "missing file",
			errorLog: "open config.yaml: no such file or directory",
			want:     "missing_files",
		},
		{
			name:     "wrong module path",
			errorLog: "go.mod: module github.com/wrong/path: invalid module path",
			want:     "wrong_module_path",
		},
		{
			name:     "unknown error",
			errorLog: "segfault at address 0x0",
			want:     "unknown",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := categorizeError(tc.errorLog)
			if got != tc.want {
				t.Errorf("categorizeError(%q) = %q, want %q", tc.errorLog, got, tc.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// AnalyzeFailurePatterns
// ---------------------------------------------------------------------------

func TestAnalyzeFailurePatterns(t *testing.T) {
	records := []testRecord{
		{"repo-a", "failed", "--- FAIL: TestFoo expected 1 got 2"},
		{"repo-a", "failed", "--- FAIL: TestBar expected true got false"},
		{"repo-b", "failed", "undefined: DoStuff syntax error"},
		{"repo-c", "shipped", ""},                                          // shipped — excluded
		{"repo-d", "failed", ""},                                           // no error log — excluded
		{"repo-e", "failed", "open data.json: no such file or directory"},
	}
	dbPath := createTestDB(t, records)

	patterns, err := AnalyzeFailurePatterns(dbPath)
	if err != nil {
		t.Fatalf("AnalyzeFailurePatterns: %v", err)
	}
	if len(patterns) == 0 {
		t.Fatal("expected at least one pattern, got none")
	}

	byCategory := make(map[string]FailurePattern)
	for _, p := range patterns {
		byCategory[p.Category] = p
	}

	// Test failures.
	tf, ok := byCategory["test_failure"]
	if !ok {
		t.Fatal("missing test_failure category")
	}
	if tf.Count != 2 {
		t.Errorf("test_failure count = %d, want 2", tf.Count)
	}
	if len(tf.AffectedRepos) != 1 || tf.AffectedRepos[0] != "repo-a" {
		t.Errorf("test_failure repos = %v, want [repo-a]", tf.AffectedRepos)
	}

	// Compilation.
	comp, ok := byCategory["compilation"]
	if !ok {
		t.Fatal("missing compilation category")
	}
	if comp.Count != 1 {
		t.Errorf("compilation count = %d, want 1", comp.Count)
	}

	// Missing files.
	mf, ok := byCategory["missing_files"]
	if !ok {
		t.Fatal("missing missing_files category")
	}
	if mf.Count != 1 {
		t.Errorf("missing_files count = %d, want 1", mf.Count)
	}
}

func TestAnalyzeFailurePatternsEmptyDB(t *testing.T) {
	records := []testRecord{
		{"repo-a", "shipped", ""},
	}
	dbPath := createTestDB(t, records)

	patterns, err := AnalyzeFailurePatterns(dbPath)
	if err != nil {
		t.Fatalf("AnalyzeFailurePatterns: %v", err)
	}
	if len(patterns) != 0 {
		t.Errorf("expected 0 patterns, got %d", len(patterns))
	}
}

func TestAnalyzeFailurePatternsBadDB(t *testing.T) {
	_, err := AnalyzeFailurePatterns("/nonexistent/path.db")
	if err == nil {
		t.Fatal("expected error for nonexistent db")
	}
}

func TestAnalyzeFailurePatternsMaxExamples(t *testing.T) {
	var records []testRecord
	for i := 0; i < 20; i++ {
		records = append(records, testRecord{
			repo:     fmt.Sprintf("repo-%d", i),
			status:   "failed",
			errorLog: fmt.Sprintf("--- FAIL: Test%d expected 1 got 0", i),
		})
	}
	dbPath := createTestDB(t, records)

	patterns, err := AnalyzeFailurePatterns(dbPath)
	if err != nil {
		t.Fatalf("AnalyzeFailurePatterns: %v", err)
	}

	for _, p := range patterns {
		if len(p.Examples) > maxExamplesPerCategory {
			t.Errorf("category %s has %d examples, max is %d", p.Category, len(p.Examples), maxExamplesPerCategory)
		}
	}
}

// ---------------------------------------------------------------------------
// SuggestPromptImprovements
// ---------------------------------------------------------------------------

func TestSuggestPromptImprovements(t *testing.T) {
	changes := []PromptChange{
		{
			File:       "build.md.tmpl",
			Reason:     "Add explicit test execution step",
			OldContent: "",
			NewContent: "Always run go test ./... before shipping.",
		},
		{
			File:       "review.md.tmpl",
			Reason:     "Check for missing files",
			OldContent: "Review the code.",
			NewContent: "Review the code. Verify all referenced files exist.",
		},
	}
	respJSON, _ := json.Marshal(changes)

	mock := &mockClaudeClient{response: string(respJSON)}
	patterns := []FailurePattern{
		{Category: "test_failure", Count: 5, Examples: []string{"FAIL"}, AffectedRepos: []string{"r1"}},
	}

	got, err := SuggestPromptImprovements(patterns, mock)
	if err != nil {
		t.Fatalf("SuggestPromptImprovements: %v", err)
	}
	if mock.calls != 1 {
		t.Errorf("expected 1 Claude call, got %d", mock.calls)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 changes, got %d", len(got))
	}
	if got[0].File != "build.md.tmpl" {
		t.Errorf("change[0].File = %q, want build.md.tmpl", got[0].File)
	}
}

func TestSuggestPromptImprovementsEmpty(t *testing.T) {
	mock := &mockClaudeClient{response: "[]"}
	got, err := SuggestPromptImprovements(nil, mock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != nil {
		t.Errorf("expected nil for empty patterns, got %v", got)
	}
	if mock.calls != 0 {
		t.Errorf("should not call Claude with no patterns, got %d calls", mock.calls)
	}
}

func TestSuggestPromptImprovementsFiltersInvalidFiles(t *testing.T) {
	changes := []PromptChange{
		{File: "build.md.tmpl", Reason: "ok", NewContent: "good"},
		{File: "malicious.sh", Reason: "bad", NewContent: "rm -rf /"},
	}
	respJSON, _ := json.Marshal(changes)

	mock := &mockClaudeClient{response: string(respJSON)}
	patterns := []FailurePattern{
		{Category: "test_failure", Count: 1, Examples: []string{"FAIL"}, AffectedRepos: []string{"r1"}},
	}

	got, err := SuggestPromptImprovements(patterns, mock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 valid change, got %d", len(got))
	}
	if got[0].File != "build.md.tmpl" {
		t.Errorf("expected build.md.tmpl, got %s", got[0].File)
	}
}

func TestSuggestPromptImprovementsClaudeError(t *testing.T) {
	mock := &mockClaudeClient{err: fmt.Errorf("api timeout")}
	patterns := []FailurePattern{
		{Category: "test_failure", Count: 1, Examples: []string{"FAIL"}, AffectedRepos: []string{"r1"}},
	}

	_, err := SuggestPromptImprovements(patterns, mock)
	if err == nil {
		t.Fatal("expected error when Claude fails")
	}
}

func TestSuggestPromptImprovementsWrappedJSON(t *testing.T) {
	changes := []PromptChange{
		{File: "seo.md.tmpl", Reason: "add llms.txt", NewContent: "Include llms.txt generation."},
	}
	respJSON, _ := json.Marshal(changes)
	wrapped := "```json\n" + string(respJSON) + "\n```"

	mock := &mockClaudeClient{response: wrapped}
	patterns := []FailurePattern{
		{Category: "missing_files", Count: 2, Examples: []string{"no such file"}, AffectedRepos: []string{"r1"}},
	}

	got, err := SuggestPromptImprovements(patterns, mock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 change, got %d", len(got))
	}
}

func TestSuggestPromptImprovementsBadJSON(t *testing.T) {
	mock := &mockClaudeClient{response: "this is not json at all"}
	patterns := []FailurePattern{
		{Category: "test_failure", Count: 1, Examples: []string{"FAIL"}, AffectedRepos: []string{"r1"}},
	}

	_, err := SuggestPromptImprovements(patterns, mock)
	if err == nil {
		t.Fatal("expected error for invalid JSON response")
	}
}

// ---------------------------------------------------------------------------
// ApplyPromptChanges
// ---------------------------------------------------------------------------

func TestApplyPromptChangesReplace(t *testing.T) {
	dir := t.TempDir()
	original := "Review the code carefully.\nCheck for bugs.\n"
	if err := os.WriteFile(filepath.Join(dir, "review.md.tmpl"), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	changes := []PromptChange{
		{
			File:       "review.md.tmpl",
			Reason:     "add file check",
			OldContent: "Check for bugs.",
			NewContent: "Check for bugs. Also verify all referenced files exist.",
		},
	}
	if err := ApplyPromptChanges(changes, dir); err != nil {
		t.Fatalf("ApplyPromptChanges: %v", err)
	}

	got, _ := os.ReadFile(filepath.Join(dir, "review.md.tmpl"))
	want := "Review the code carefully.\nCheck for bugs. Also verify all referenced files exist.\n"
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", string(got), want)
	}
}

func TestApplyPromptChangesAppend(t *testing.T) {
	dir := t.TempDir()
	original := "Build the project.\n"
	if err := os.WriteFile(filepath.Join(dir, "build.md.tmpl"), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	changes := []PromptChange{
		{
			File:       "build.md.tmpl",
			Reason:     "add test step",
			OldContent: "",
			NewContent: "Always run tests before shipping.",
		},
	}
	if err := ApplyPromptChanges(changes, dir); err != nil {
		t.Fatalf("ApplyPromptChanges: %v", err)
	}

	got, _ := os.ReadFile(filepath.Join(dir, "build.md.tmpl"))
	if want := "Build the project.\n\nAlways run tests before shipping.\n"; string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", string(got), want)
	}
}

func TestApplyPromptChangesCreateNew(t *testing.T) {
	dir := t.TempDir()

	changes := []PromptChange{
		{
			File:       "seo.md.tmpl",
			Reason:     "create seo prompt",
			OldContent: "",
			NewContent: "Optimize for search engines.",
		},
	}
	if err := ApplyPromptChanges(changes, dir); err != nil {
		t.Fatalf("ApplyPromptChanges: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(dir, "seo.md.tmpl"))
	if err != nil {
		t.Fatalf("file not created: %v", err)
	}
	if want := "Optimize for search engines.\n"; string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", string(got), want)
	}
}

func TestApplyPromptChangesOldContentNotFound(t *testing.T) {
	dir := t.TempDir()
	original := "Existing content.\n"
	if err := os.WriteFile(filepath.Join(dir, "build.md.tmpl"), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	changes := []PromptChange{
		{
			File:       "build.md.tmpl",
			Reason:     "fix something",
			OldContent: "This text does not exist in the file",
			NewContent: "New text added instead.",
		},
	}
	if err := ApplyPromptChanges(changes, dir); err != nil {
		t.Fatalf("ApplyPromptChanges: %v", err)
	}

	got, _ := os.ReadFile(filepath.Join(dir, "build.md.tmpl"))
	if want := "Existing content.\n\nNew text added instead.\n"; string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", string(got), want)
	}
}

func TestApplyPromptChangesMultiple(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "build.md.tmpl"), []byte("Build things.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "seo.md.tmpl"), []byte("SEO things.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	changes := []PromptChange{
		{File: "build.md.tmpl", Reason: "a", OldContent: "", NewContent: "Extra build instruction."},
		{File: "seo.md.tmpl", Reason: "b", OldContent: "SEO things.", NewContent: "Better SEO things."},
	}
	if err := ApplyPromptChanges(changes, dir); err != nil {
		t.Fatalf("ApplyPromptChanges: %v", err)
	}

	buildGot, _ := os.ReadFile(filepath.Join(dir, "build.md.tmpl"))
	if want := "Build things.\n\nExtra build instruction.\n"; string(buildGot) != want {
		t.Errorf("build got:\n%s\nwant:\n%s", string(buildGot), want)
	}
	seoGot, _ := os.ReadFile(filepath.Join(dir, "seo.md.tmpl"))
	if want := "Better SEO things.\n"; string(seoGot) != want {
		t.Errorf("seo got:\n%s\nwant:\n%s", string(seoGot), want)
	}
}

// ---------------------------------------------------------------------------
// Helper functions
// ---------------------------------------------------------------------------

func TestTruncate(t *testing.T) {
	if got := truncate("hello", 10); got != "hello" {
		t.Errorf("truncate short = %q, want hello", got)
	}
	if got := truncate("hello world", 5); got != "hello..." {
		t.Errorf("truncate long = %q, want hello...", got)
	}
}

func TestBuildImprovementPrompt(t *testing.T) {
	patterns := []FailurePattern{
		{
			Category:      "test_failure",
			Count:         3,
			Examples:      []string{"FAIL TestFoo"},
			AffectedRepos: []string{"repo-a", "repo-b"},
		},
	}
	prompt := buildImprovementPrompt(patterns)
	if prompt == "" {
		t.Fatal("empty prompt")
	}
	for _, want := range []string{"test_failure", "3 occurrences", "repo-a", "FAIL TestFoo", "build.md.tmpl"} {
		if !stringContains(prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
}

func stringContains(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Run (integration-level with mocks)
// ---------------------------------------------------------------------------

func TestRunNoFailures(t *testing.T) {
	records := []testRecord{
		{"repo-a", "shipped", ""},
	}
	dbPath := createTestDB(t, records)
	mock := &mockClaudeClient{response: "[]"}

	err := Run(dbPath, t.TempDir(), t.TempDir(), mock)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if mock.calls != 0 {
		t.Errorf("should not call Claude with no failures, got %d calls", mock.calls)
	}
}

func TestRunNoChanges(t *testing.T) {
	records := []testRecord{
		{"repo-a", "failed", "--- FAIL: TestFoo expected 1 got 0"},
	}
	dbPath := createTestDB(t, records)
	// Claude returns empty array — no changes suggested.
	mock := &mockClaudeClient{response: "[]"}

	err := Run(dbPath, t.TempDir(), t.TempDir(), mock)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if mock.calls != 1 {
		t.Errorf("expected 1 Claude call, got %d", mock.calls)
	}
}
