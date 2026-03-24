package reporter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/timholm/factory-brain/internal/collector"
)

// testHealth returns a realistic HealthReport for testing.
func testHealth() *collector.HealthReport {
	return &collector.HealthReport{
		Timestamp: time.Date(2026, 3, 23, 12, 0, 0, 0, time.UTC),
		Pods: []collector.PodStatus{
			{Name: "idea-engine-0", Status: "Running", Ready: "1/1", Restarts: 0, Age: "3d"},
			{Name: "builder-0", Status: "Running", Ready: "1/1", Restarts: 2, Age: "3d"},
			{Name: "scorer-0", Status: "CrashLoopBackOff", Ready: "0/1", Restarts: 12, Age: "1d"},
		},
		PaperCount:     45000,
		EmbeddingCount: 42000,
		BuildsShipped:  8,
		BuildsFailed:   3,
		BuildsQueued:   2,
	}
}

func testBuilds() *BuildStats {
	return &BuildStats{
		SpecsGenerated:  15,
		BuildsAttempted: 12,
		BuildsShipped:   8,
		BuildsFailed:    4,
		ReposPushed:     8,
	}
}

func testQuality() *QualityReport {
	return &QualityReport{
		AverageScore:   82,
		ReposWithTests: 7,
		TotalRepos:     8,
		ReposWithSEO:   6,
		ReposWithRefs:  5,
	}
}

func testCosts() *CostReport {
	return &CostReport{
		TotalSpent:     4.75,
		CostPerShipped: 0.59,
		WastedOnFails:  1.20,
	}
}

func testFixes() []Fix {
	return []Fix{
		{
			Severity:  SeverityCritical,
			Component: "scorer",
			Issue:     "CrashLoopBackOff due to OOM",
			FixAction: "Increased memory limit to 2Gi",
			Result:    "Pod stable",
		},
		{
			Severity:  SeverityMedium,
			Component: "builder",
			Issue:     "Stale lockfile in build cache",
			FixAction: "Cleared /tmp/build-cache",
			Result:    "Builds resumed",
		},
	}
}

func TestGenerateReport_FullData(t *testing.T) {
	report := GenerateReport(testHealth(), testBuilds(), testQuality(), testCosts(), testFixes())

	// Check header
	if !strings.Contains(report, "# Factory Daily Report") {
		t.Error("missing report header")
	}

	// Pipeline Health section
	if !strings.Contains(report, "## Pipeline Health") {
		t.Error("missing Pipeline Health section")
	}
	if !strings.Contains(report, "2/3 running") {
		t.Error("expected 2/3 running pods")
	}
	if !strings.Contains(report, "45000 papers") {
		t.Error("missing paper count")
	}
	if !strings.Contains(report, "42000 embeddings") {
		t.Error("missing embedding count")
	}

	// Today's Production section
	if !strings.Contains(report, "## Today's Production") {
		t.Error("missing Today's Production section")
	}
	if !strings.Contains(report, "specs from idea-engine: 15") {
		t.Error("missing spec count")
	}
	if !strings.Contains(report, "67% success rate") {
		t.Errorf("expected 67%% success rate, got report:\n%s", report)
	}

	// Quality section
	if !strings.Contains(report, "## Quality Metrics") {
		t.Error("missing Quality Metrics section")
	}
	if !strings.Contains(report, "82/100") {
		t.Error("missing average score")
	}

	// Cost section
	if !strings.Contains(report, "## Cost Analysis") {
		t.Error("missing Cost Analysis section")
	}
	if !strings.Contains(report, "$4.75") {
		t.Error("missing total cost")
	}
	if !strings.Contains(report, "$0.59") {
		t.Error("missing cost per shipped")
	}

	// Issues table
	if !strings.Contains(report, "## Issues Found & Fixed") {
		t.Error("missing Issues section")
	}
	if !strings.Contains(report, "| CRITICAL | scorer |") {
		t.Error("missing critical fix row")
	}
	if !strings.Contains(report, "| MEDIUM | builder |") {
		t.Error("missing medium fix row")
	}

	// Recommendations
	if !strings.Contains(report, "## Recommendations") {
		t.Error("missing Recommendations section")
	}
	// Should flag the CrashLoopBackOff pod
	if !strings.Contains(report, "scorer-0") {
		t.Error("expected recommendation about crashed pod")
	}
	// Should flag 12 restarts
	if !strings.Contains(report, "12 restarts") {
		t.Error("expected recommendation about restarts")
	}
	// Should flag critical issues
	if !strings.Contains(report, "critical issues") {
		t.Error("expected recommendation about critical issues")
	}
}

func TestGenerateReport_NilInputs(t *testing.T) {
	report := GenerateReport(nil, nil, nil, nil, nil)

	if !strings.Contains(report, "# Factory Daily Report") {
		t.Error("missing report header with nil inputs")
	}
	if !strings.Contains(report, "No health data available") {
		t.Error("expected health placeholder")
	}
	if !strings.Contains(report, "No build data available") {
		t.Error("expected build placeholder")
	}
	if !strings.Contains(report, "No quality data available") {
		t.Error("expected quality placeholder")
	}
	if !strings.Contains(report, "No cost data available") {
		t.Error("expected cost placeholder")
	}
	if !strings.Contains(report, "No issues found today") {
		t.Error("expected no-issues placeholder")
	}
	if !strings.Contains(report, "No recommendations") {
		t.Error("expected no-recommendations placeholder")
	}
}

func TestGenerateReport_ZeroBuilds(t *testing.T) {
	builds := &BuildStats{
		SpecsGenerated:  0,
		BuildsAttempted: 0,
		BuildsShipped:   0,
		BuildsFailed:    0,
		ReposPushed:     0,
	}
	report := GenerateReport(nil, builds, nil, nil, nil)

	// 0 attempts => 0% success rate, should not panic on division
	if !strings.Contains(report, "0% success rate") {
		t.Error("expected 0% success rate with zero attempts")
	}
}

func TestGenerateReport_LowQualityRecommendations(t *testing.T) {
	quality := &QualityReport{
		AverageScore:   55,
		ReposWithTests: 2,
		TotalRepos:     10,
		ReposWithSEO:   3,
		ReposWithRefs:  1,
	}
	report := GenerateReport(nil, nil, quality, nil, nil)

	if !strings.Contains(report, "repos have tests") {
		t.Error("expected test coverage recommendation")
	}
	if !strings.Contains(report, "repo score is 55") {
		t.Error("expected low score recommendation")
	}
}

func TestGenerateReport_HighCostRecommendation(t *testing.T) {
	costs := &CostReport{
		TotalSpent:     50.00,
		CostPerShipped: 12.50,
		WastedOnFails:  25.00,
	}
	report := GenerateReport(nil, nil, nil, costs, nil)

	if !strings.Contains(report, "$12.50") {
		t.Error("expected high cost recommendation")
	}
	if !strings.Contains(report, "optimize model routing") {
		t.Error("expected cost optimization recommendation")
	}
}

func TestGenerateReport_LowBuildSuccessRate(t *testing.T) {
	builds := &BuildStats{
		SpecsGenerated:  10,
		BuildsAttempted: 20,
		BuildsShipped:   4,
		BuildsFailed:    16,
		ReposPushed:     4,
	}
	report := GenerateReport(nil, builds, nil, nil, nil)

	if !strings.Contains(report, "20% success rate") {
		t.Errorf("expected 20%% success rate in report")
	}
	if !strings.Contains(report, "review spec quality") {
		t.Error("expected low success rate recommendation")
	}
}

func TestGenerateReport_QueueDepthRecommendation(t *testing.T) {
	health := &collector.HealthReport{
		Pods:         []collector.PodStatus{{Name: "builder-0", Status: "Running"}},
		BuildsQueued: 25,
	}
	report := GenerateReport(health, nil, nil, nil, nil)

	if !strings.Contains(report, "scaling builder pods") {
		t.Error("expected queue depth recommendation")
	}
}

func TestSaveReport(t *testing.T) {
	dir := t.TempDir()
	content := "# Test Report\nSome content here.\n"

	path, err := SaveReport(content, dir)
	if err != nil {
		t.Fatalf("SaveReport: %v", err)
	}

	// Verify file exists
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved report: %v", err)
	}
	if string(data) != content {
		t.Errorf("content mismatch: got %q, want %q", string(data), content)
	}

	// Verify filename is date-based
	base := filepath.Base(path)
	today := time.Now().UTC().Format("2006-01-02")
	expected := today + ".md"
	if base != expected {
		t.Errorf("filename: got %q, want %q", base, expected)
	}
}

func TestSaveReport_CreatesDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "reports")

	_, err := SaveReport("test", dir)
	if err != nil {
		t.Fatalf("SaveReport with nested dir: %v", err)
	}

	// Verify directory was created
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat dir: %v", err)
	}
	if !info.IsDir() {
		t.Error("expected directory to be created")
	}
}

func TestListReports(t *testing.T) {
	dir := t.TempDir()

	// Create some report files
	dates := []string{"2026-03-21", "2026-03-23", "2026-03-22"}
	for _, d := range dates {
		err := os.WriteFile(filepath.Join(dir, d+".md"), []byte("report "+d), 0o644)
		if err != nil {
			t.Fatalf("write test file: %v", err)
		}
	}

	// Add a non-report file that should be ignored
	err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("not a report"), 0o644)
	if err != nil {
		t.Fatalf("write notes.txt: %v", err)
	}

	reports, err := ListReports(dir)
	if err != nil {
		t.Fatalf("ListReports: %v", err)
	}

	if len(reports) != 3 {
		t.Fatalf("expected 3 reports, got %d", len(reports))
	}

	// Verify newest-first ordering
	if reports[0].Date != "2026-03-23" {
		t.Errorf("first report: got %q, want 2026-03-23", reports[0].Date)
	}
	if reports[1].Date != "2026-03-22" {
		t.Errorf("second report: got %q, want 2026-03-22", reports[1].Date)
	}
	if reports[2].Date != "2026-03-21" {
		t.Errorf("third report: got %q, want 2026-03-21", reports[2].Date)
	}

	// Verify file paths
	for _, r := range reports {
		if !strings.HasPrefix(r.FilePath, dir) {
			t.Errorf("FilePath %q should start with %q", r.FilePath, dir)
		}
		if r.SizeBytes == 0 {
			t.Errorf("SizeBytes should be > 0 for %s", r.Date)
		}
	}
}

func TestListReports_EmptyDir(t *testing.T) {
	dir := t.TempDir()

	reports, err := ListReports(dir)
	if err != nil {
		t.Fatalf("ListReports on empty dir: %v", err)
	}
	if len(reports) != 0 {
		t.Errorf("expected 0 reports, got %d", len(reports))
	}
}

func TestListReports_NonexistentDir(t *testing.T) {
	_, err := ListReports("/nonexistent/path/to/reports")
	if err == nil {
		t.Error("expected error for nonexistent directory")
	}
}

func TestGetLatestReport(t *testing.T) {
	dir := t.TempDir()

	// Create reports
	os.WriteFile(filepath.Join(dir, "2026-03-21.md"), []byte("old report"), 0o644)
	os.WriteFile(filepath.Join(dir, "2026-03-23.md"), []byte("latest report"), 0o644)
	os.WriteFile(filepath.Join(dir, "2026-03-22.md"), []byte("middle report"), 0o644)

	content, err := GetLatestReport(dir)
	if err != nil {
		t.Fatalf("GetLatestReport: %v", err)
	}
	if content != "latest report" {
		t.Errorf("got %q, want %q", content, "latest report")
	}
}

func TestGetLatestReport_EmptyDir(t *testing.T) {
	dir := t.TempDir()

	_, err := GetLatestReport(dir)
	if err == nil {
		t.Error("expected error for empty reports dir")
	}
	if !strings.Contains(err.Error(), "no reports found") {
		t.Errorf("expected 'no reports found' error, got: %v", err)
	}
}

func TestSeverityConstants(t *testing.T) {
	// Ensure severity constants are correct strings
	if SeverityCritical != "CRITICAL" {
		t.Errorf("SeverityCritical: got %q", SeverityCritical)
	}
	if SeverityHigh != "HIGH" {
		t.Errorf("SeverityHigh: got %q", SeverityHigh)
	}
	if SeverityMedium != "MEDIUM" {
		t.Errorf("SeverityMedium: got %q", SeverityMedium)
	}
	if SeverityLow != "LOW" {
		t.Errorf("SeverityLow: got %q", SeverityLow)
	}
}

func TestGenerateReport_MarkdownStructure(t *testing.T) {
	report := GenerateReport(testHealth(), testBuilds(), testQuality(), testCosts(), testFixes())

	// Verify all required sections exist in order
	sections := []string{
		"# Factory Daily Report",
		"## Pipeline Health",
		"## Today's Production",
		"## Quality Metrics",
		"## Cost Analysis",
		"## Issues Found & Fixed",
		"## Recommendations",
	}

	lastIdx := -1
	for _, sec := range sections {
		idx := strings.Index(report, sec)
		if idx == -1 {
			t.Errorf("missing section: %s", sec)
			continue
		}
		if idx <= lastIdx {
			t.Errorf("section %q appears before previous section (idx %d <= %d)", sec, idx, lastIdx)
		}
		lastIdx = idx
	}

	// Verify markdown table structure in Issues section
	if !strings.Contains(report, "| Severity | Component | Issue | Fix | Result |") {
		t.Error("missing table header")
	}
	if !strings.Contains(report, "|----------|-----------|-------|-----|--------|") {
		t.Error("missing table separator")
	}
}

func TestGenerateReport_EmptyFixes(t *testing.T) {
	report := GenerateReport(testHealth(), testBuilds(), testQuality(), testCosts(), []Fix{})

	if !strings.Contains(report, "No issues found today") {
		t.Error("expected 'No issues found today' with empty fixes slice")
	}
	// Should NOT have a table header
	if strings.Contains(report, "| Severity |") {
		t.Error("should not have table header with no fixes")
	}
}

func TestGenerateReport_AllNominal(t *testing.T) {
	// All healthy, good success rate, good quality, low cost, no fixes
	health := &collector.HealthReport{
		Pods: []collector.PodStatus{
			{Name: "a", Status: "Running"},
			{Name: "b", Status: "Running"},
		},
		BuildsQueued: 1,
	}
	builds := &BuildStats{
		BuildsAttempted: 10,
		BuildsShipped:   9,
		BuildsFailed:    1,
	}
	quality := &QualityReport{
		AverageScore:   90,
		ReposWithTests: 9,
		TotalRepos:     10,
		ReposWithSEO:   8,
		ReposWithRefs:  7,
	}
	costs := &CostReport{
		CostPerShipped: 0.50,
	}

	report := GenerateReport(health, builds, quality, costs, nil)

	if !strings.Contains(report, "No recommendations") {
		t.Error("expected 'No recommendations' when everything is nominal")
	}
}
