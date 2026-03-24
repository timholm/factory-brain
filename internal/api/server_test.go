package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	dir := t.TempDir()
	reportsDir := filepath.Join(dir, "reports")
	if err := os.MkdirAll(reportsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// No real DB in tests — pass empty path for graceful fallback
	s := New(reportsDir, "")
	return s, reportsDir
}

func doRequest(t *testing.T, s *Server, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestHealthEndpoint(t *testing.T) {
	s, _ := newTestServer(t)
	rec := doRequest(t, s, "GET", "/health")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}

	status, ok := body["status"].(string)
	if !ok || status != "ok" {
		t.Fatalf("expected status ok, got %v", body["status"])
	}

	if body["timestamp"] == nil {
		t.Fatal("expected timestamp in response")
	}
}

func TestHealthDegraded(t *testing.T) {
	// Point reports dir at a nonexistent path
	s := New("/tmp/does-not-exist-factory-brain-test-"+t.Name(), "")
	rec := doRequest(t, s, "GET", "/health")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}

	if body["status"] != "degraded" {
		t.Fatalf("expected degraded, got %v", body["status"])
	}
}

func TestReportsEndpointEmpty(t *testing.T) {
	s, _ := newTestServer(t)
	rec := doRequest(t, s, "GET", "/reports")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var reports []ReportEntry
	if err := json.NewDecoder(rec.Body).Decode(&reports); err != nil {
		t.Fatal(err)
	}

	if len(reports) != 0 {
		t.Fatalf("expected 0 reports, got %d", len(reports))
	}
}

func TestReportsEndpointWithFiles(t *testing.T) {
	s, reportsDir := newTestServer(t)

	// Create some report files
	for _, name := range []string{
		"report-2026-03-21.md",
		"report-2026-03-22.md",
		"report-2026-03-23.md",
		"notes.txt", // should be ignored
	} {
		if err := os.WriteFile(filepath.Join(reportsDir, name), []byte("# Report\ntest"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	rec := doRequest(t, s, "GET", "/reports")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var reports []ReportEntry
	if err := json.NewDecoder(rec.Body).Decode(&reports); err != nil {
		t.Fatal(err)
	}

	if len(reports) != 3 {
		t.Fatalf("expected 3 reports, got %d", len(reports))
	}

	// Should be sorted newest first
	if reports[0].Date != "2026-03-23" {
		t.Fatalf("expected newest first, got %s", reports[0].Date)
	}
}

func TestReportEndpointLatest(t *testing.T) {
	s, reportsDir := newTestServer(t)

	os.WriteFile(filepath.Join(reportsDir, "report-2026-03-21.md"), []byte("# Old Report"), 0o644)
	os.WriteFile(filepath.Join(reportsDir, "report-2026-03-23.md"), []byte("# Latest Report\nall good"), 0o644)

	rec := doRequest(t, s, "GET", "/report")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}

	content, ok := body["content"].(string)
	if !ok || !strings.Contains(content, "Latest Report") {
		t.Fatalf("expected latest report content, got %v", body["content"])
	}

	if body["date"] != "2026-03-23" {
		t.Fatalf("expected date 2026-03-23, got %v", body["date"])
	}
}

func TestReportEndpointNoReports(t *testing.T) {
	s, _ := newTestServer(t)
	rec := doRequest(t, s, "GET", "/report")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
}

func TestIssuesEndpointNoDb(t *testing.T) {
	s, _ := newTestServer(t)
	rec := doRequest(t, s, "GET", "/issues")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var issues []Issue
	if err := json.NewDecoder(rec.Body).Decode(&issues); err != nil {
		t.Fatal(err)
	}
	if len(issues) != 0 {
		t.Fatalf("expected 0 issues, got %d", len(issues))
	}
}

func TestFixesEndpointNoDb(t *testing.T) {
	s, _ := newTestServer(t)
	rec := doRequest(t, s, "GET", "/fixes")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var fixes []Fix
	if err := json.NewDecoder(rec.Body).Decode(&fixes); err != nil {
		t.Fatal(err)
	}
	if len(fixes) != 0 {
		t.Fatalf("expected 0 fixes, got %d", len(fixes))
	}
}

func TestStatsEndpointNoDb(t *testing.T) {
	s, _ := newTestServer(t)
	rec := doRequest(t, s, "GET", "/stats")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var stats Stats
	if err := json.NewDecoder(rec.Body).Decode(&stats); err != nil {
		t.Fatal(err)
	}
	// All zeros is fine
	if stats.ShipRate != 0 {
		t.Fatalf("expected 0 ship rate, got %f", stats.ShipRate)
	}
}

func TestQualityEndpointNoDb(t *testing.T) {
	s, _ := newTestServer(t)
	rec := doRequest(t, s, "GET", "/quality")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var entries []QualityEntry
	if err := json.NewDecoder(rec.Body).Decode(&entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 entries, got %d", len(entries))
	}
}

func TestCostsEndpointNoDb(t *testing.T) {
	s, _ := newTestServer(t)
	rec := doRequest(t, s, "GET", "/costs")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var entries []CostEntry
	if err := json.NewDecoder(rec.Body).Decode(&entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 entries, got %d", len(entries))
	}
}

func TestDashboardEndpoint(t *testing.T) {
	s, _ := newTestServer(t)
	rec := doRequest(t, s, "GET", "/")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	ct := rec.Header().Get("Content-Type")
	if !strings.Contains(ct, "text/html") {
		t.Fatalf("expected text/html, got %s", ct)
	}

	body, _ := io.ReadAll(rec.Body)
	html := string(body)

	// Verify key dashboard elements
	checks := []string{
		"factory-brain",
		"#0a0a0f",
		"#00ff88",
		"Pipeline Status",
		"Today's Numbers",
		"Quality Score",
		"Cost Summary",
		"Active Issues",
		"Recent Fixes",
		"auto-refreshes every 60s",
		`meta http-equiv="refresh" content="60"`,
	}
	for _, c := range checks {
		if !strings.Contains(html, c) {
			t.Errorf("dashboard missing expected content: %q", c)
		}
	}
}

func TestDashboard404ForOtherPaths(t *testing.T) {
	s, _ := newTestServer(t)
	rec := doRequest(t, s, "GET", "/nonexistent")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
}

func TestExtractDate(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"report-2026-03-23.md", "2026-03-23"},
		{"report-2026-03-01.json", "2026-03-01"},
		{"daily-2025-12-31.md", "2025-12-31"},
		{"random.md", "random.md"},
	}
	for _, tt := range tests {
		got := extractDate(tt.input)
		if got != tt.expected {
			t.Errorf("extractDate(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}

func TestScoreToGrade(t *testing.T) {
	tests := []struct {
		score float64
		grade string
	}{
		{95, "A"},
		{85, "B"},
		{75, "C"},
		{65, "D"},
		{50, "F"},
		{0, "F"},
	}
	for _, tt := range tests {
		got := scoreToGrade(tt.score)
		if got != tt.grade {
			t.Errorf("scoreToGrade(%.0f) = %q, want %q", tt.score, got, tt.grade)
		}
	}
}

func TestEscapeHTML(t *testing.T) {
	input := `<script>alert("xss")</script> & more`
	got := escapeHTML(input)
	if strings.Contains(got, "<script>") {
		t.Fatal("HTML not escaped")
	}
	if !strings.Contains(got, "&lt;script&gt;") {
		t.Fatalf("expected escaped HTML, got %s", got)
	}
}

func TestJSONContentType(t *testing.T) {
	s, _ := newTestServer(t)
	endpoints := []string{"/health", "/reports", "/issues", "/fixes", "/stats", "/quality", "/costs"}

	for _, ep := range endpoints {
		rec := doRequest(t, s, "GET", ep)
		ct := rec.Header().Get("Content-Type")
		if !strings.Contains(ct, "application/json") {
			t.Errorf("%s: expected application/json, got %s", ep, ct)
		}
	}
}
