package reporter

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/timholm/factory-brain/internal/collector"
)

// BuildStats summarizes build activity for the report period.
type BuildStats struct {
	SpecsGenerated  int // new specs from idea-engine
	BuildsAttempted int
	BuildsShipped   int
	BuildsFailed    int
	ReposPushed     int // repos pushed to GitHub
}

// QualityReport holds aggregate quality metrics across repos.
type QualityReport struct {
	AverageScore   float64 // 0-100
	ReposWithTests int
	TotalRepos     int
	ReposWithSEO   int
	ReposWithRefs  int
}

// CostReport holds LLM and compute cost data.
type CostReport struct {
	TotalSpent     float64
	CostPerShipped float64
	WastedOnFails  float64
}

// Severity levels for issues.
const (
	SeverityCritical = "CRITICAL"
	SeverityHigh     = "HIGH"
	SeverityMedium   = "MEDIUM"
	SeverityLow      = "LOW"
)

// Fix describes an issue that was detected and optionally remediated.
type Fix struct {
	Severity  string
	Component string
	Issue     string
	FixAction string
	Result    string
}

// ReportSummary is a lightweight entry returned by ListReports.
type ReportSummary struct {
	Date      string // YYYY-MM-DD
	FilePath  string
	SizeBytes int64
}

// GenerateReport produces a Markdown daily report from the collected data.
// All pointer arguments are optional -- nil values produce placeholder sections.
func GenerateReport(
	health *collector.HealthReport,
	builds *BuildStats,
	quality *QualityReport,
	costs *CostReport,
	fixes []Fix,
) string {
	now := time.Now().UTC()
	date := now.Format("2006-01-02")

	var b strings.Builder

	// Header
	fmt.Fprintf(&b, "# Factory Daily Report — %s\n\n", date)

	// --- Pipeline Health ---
	b.WriteString("## Pipeline Health\n")
	if health != nil {
		podsRunning := 0
		podsTotal := len(health.Pods)
		for _, p := range health.Pods {
			if strings.EqualFold(p.Status, "Running") {
				podsRunning++
			}
		}
		fmt.Fprintf(&b, "- Pods: %d/%d running\n", podsRunning, podsTotal)
		fmt.Fprintf(&b, "- Postgres: %d papers, %d embeddings\n", health.PaperCount, health.EmbeddingCount)
		fmt.Fprintf(&b, "- Build queue: %d shipped, %d failed, %d queued\n",
			health.BuildsShipped, health.BuildsFailed, health.BuildsQueued)
	} else {
		b.WriteString("- No health data available\n")
	}
	b.WriteString("\n")

	// --- Today's Production ---
	b.WriteString("## Today's Production\n")
	if builds != nil {
		fmt.Fprintf(&b, "- New specs from idea-engine: %d\n", builds.SpecsGenerated)
		fmt.Fprintf(&b, "- Builds attempted: %d\n", builds.BuildsAttempted)
		successRate := 0.0
		if builds.BuildsAttempted > 0 {
			successRate = float64(builds.BuildsShipped) / float64(builds.BuildsAttempted) * 100
		}
		fmt.Fprintf(&b, "- Builds shipped: %d (%.0f%% success rate)\n", builds.BuildsShipped, successRate)
		fmt.Fprintf(&b, "- Builds failed: %d\n", builds.BuildsFailed)
		fmt.Fprintf(&b, "- Repos pushed to GitHub: %d\n", builds.ReposPushed)
	} else {
		b.WriteString("- No build data available\n")
	}
	b.WriteString("\n")

	// --- Quality Metrics ---
	b.WriteString("## Quality Metrics\n")
	if quality != nil && quality.TotalRepos > 0 {
		fmt.Fprintf(&b, "- Average repo score: %.0f/100\n", quality.AverageScore)
		testPct := float64(quality.ReposWithTests) / float64(quality.TotalRepos) * 100
		seoPct := float64(quality.ReposWithSEO) / float64(quality.TotalRepos) * 100
		refPct := float64(quality.ReposWithRefs) / float64(quality.TotalRepos) * 100
		fmt.Fprintf(&b, "- Repos with tests: %.0f%%\n", testPct)
		fmt.Fprintf(&b, "- Repos with full SEO: %.0f%%\n", seoPct)
		fmt.Fprintf(&b, "- Repos with references: %.0f%%\n", refPct)
	} else {
		b.WriteString("- No quality data available\n")
	}
	b.WriteString("\n")

	// --- Cost Analysis ---
	b.WriteString("## Cost Analysis\n")
	if costs != nil {
		fmt.Fprintf(&b, "- Total spent today: $%.2f\n", costs.TotalSpent)
		fmt.Fprintf(&b, "- Cost per shipped repo: $%.2f\n", costs.CostPerShipped)
		fmt.Fprintf(&b, "- Wasted on failures: $%.2f\n", costs.WastedOnFails)
	} else {
		b.WriteString("- No cost data available\n")
	}
	b.WriteString("\n")

	// --- Issues Found & Fixed ---
	b.WriteString("## Issues Found & Fixed\n")
	if len(fixes) > 0 {
		b.WriteString("| Severity | Component | Issue | Fix | Result |\n")
		b.WriteString("|----------|-----------|-------|-----|--------|\n")
		for _, f := range fixes {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n",
				f.Severity, f.Component, f.Issue, f.FixAction, f.Result)
		}
	} else {
		b.WriteString("No issues found today.\n")
	}
	b.WriteString("\n")

	// --- Recommendations ---
	b.WriteString("## Recommendations\n")
	recs := generateRecommendations(health, builds, quality, costs, fixes)
	if len(recs) > 0 {
		for i, r := range recs {
			fmt.Fprintf(&b, "%d. %s\n", i+1, r)
		}
	} else {
		b.WriteString("No recommendations — all systems nominal.\n")
	}

	return b.String()
}

// SaveReport writes the report content to reportsDir/YYYY-MM-DD.md.
// Creates reportsDir if it doesn't exist. Returns the file path written.
func SaveReport(content string, reportsDir string) (string, error) {
	if err := os.MkdirAll(reportsDir, 0o755); err != nil {
		return "", fmt.Errorf("create reports dir: %w", err)
	}

	date := time.Now().UTC().Format("2006-01-02")
	filename := filepath.Join(reportsDir, date+".md")

	if err := os.WriteFile(filename, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("write report: %w", err)
	}

	return filename, nil
}

// ListReports returns all report files in reportsDir sorted newest-first.
func ListReports(reportsDir string) ([]ReportSummary, error) {
	entries, err := os.ReadDir(reportsDir)
	if err != nil {
		return nil, fmt.Errorf("read reports dir: %w", err)
	}

	var reports []ReportSummary
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		date := strings.TrimSuffix(e.Name(), ".md")
		reports = append(reports, ReportSummary{
			Date:      date,
			FilePath:  filepath.Join(reportsDir, e.Name()),
			SizeBytes: info.Size(),
		})
	}

	// Sort newest-first by date string (YYYY-MM-DD sorts lexicographically).
	sort.Slice(reports, func(i, j int) bool {
		return reports[i].Date > reports[j].Date
	})

	return reports, nil
}

// GetLatestReport reads and returns the content of the most recent report.
func GetLatestReport(reportsDir string) (string, error) {
	reports, err := ListReports(reportsDir)
	if err != nil {
		return "", err
	}
	if len(reports) == 0 {
		return "", fmt.Errorf("no reports found in %s", reportsDir)
	}

	data, err := os.ReadFile(reports[0].FilePath)
	if err != nil {
		return "", fmt.Errorf("read report %s: %w", reports[0].FilePath, err)
	}
	return string(data), nil
}

// generateRecommendations produces actionable advice based on the data.
func generateRecommendations(
	health *collector.HealthReport,
	builds *BuildStats,
	quality *QualityReport,
	costs *CostReport,
	fixes []Fix,
) []string {
	var recs []string

	// Pod health checks
	if health != nil {
		for _, p := range health.Pods {
			if !strings.EqualFold(p.Status, "Running") {
				recs = append(recs, fmt.Sprintf("Pod %q is %s — investigate and restart", p.Name, p.Status))
			}
			if p.Restarts > 5 {
				recs = append(recs, fmt.Sprintf("Pod %q has %d restarts — check for OOM or crash loops", p.Name, p.Restarts))
			}
		}
		if health.BuildsQueued > 10 {
			recs = append(recs, fmt.Sprintf("Build queue depth is %d — consider scaling builder pods", health.BuildsQueued))
		}
	}

	// Build success rate
	if builds != nil && builds.BuildsAttempted > 0 {
		rate := float64(builds.BuildsShipped) / float64(builds.BuildsAttempted) * 100
		if rate < 50 {
			recs = append(recs, fmt.Sprintf("Build success rate is %.0f%% — review spec quality or builder prompts", rate))
		}
	}

	// Quality
	if quality != nil && quality.TotalRepos > 0 {
		testPct := float64(quality.ReposWithTests) / float64(quality.TotalRepos) * 100
		if testPct < 80 {
			recs = append(recs, fmt.Sprintf("Only %.0f%% of repos have tests — tighten builder requirements", testPct))
		}
		if quality.AverageScore < 70 {
			recs = append(recs, fmt.Sprintf("Average repo score is %.0f/100 — review quality gate thresholds", quality.AverageScore))
		}
	}

	// Cost efficiency
	if costs != nil && costs.CostPerShipped > 5.0 {
		recs = append(recs, fmt.Sprintf("Cost per shipped repo is $%.2f — optimize model routing or reduce retries", costs.CostPerShipped))
	}

	// Critical fixes
	criticalCount := 0
	for _, f := range fixes {
		if f.Severity == SeverityCritical {
			criticalCount++
		}
	}
	if criticalCount > 0 {
		recs = append(recs, fmt.Sprintf("%d critical issues found today — review root causes to prevent recurrence", criticalCount))
	}

	return recs
}
