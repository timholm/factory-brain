package analyzer

import (
	"github.com/timholm/factory-brain/internal/collector"
	"github.com/timholm/factory-brain/internal/config"
)

// DiagnosticResult contains the outcome of a health diagnostic run.
type DiagnosticResult struct {
	HealthStatus string  // "healthy", "degraded", "critical"
	Issues       []Issue
}

// QualityResult is the output of build quality analysis.
type QualityResult struct {
	Score          float64 // 0.0 to 1.0
	TotalBuilds    int
	PassingBuilds  int
	Issues         []string
}

// IdeaQualityResult is the output of idea/spec quality analysis.
type IdeaQualityResult struct {
	AvgScore       float64
	TotalSpecs     int
	HighQuality    int
	LowQuality     int
	Recommendations []string
}

// Analyzer runs diagnostics and quality analysis on factory data.
type Analyzer struct {
	cfg *config.Config
}

// New creates a new Analyzer.
func New(cfg *config.Config) *Analyzer {
	return &Analyzer{cfg: cfg}
}

// RunDiagnostics analyzes a health report and returns diagnostic results.
func (a *Analyzer) RunDiagnostics(report *collector.HealthReport) (*DiagnosticResult, error) {
	result := &DiagnosticResult{HealthStatus: "healthy"}

	// Check for failed builds
	if report.BuildsFailed > 0 {
		result.Issues = append(result.Issues, Issue{
			Severity:    "warning",
			Component:   "build-pipeline",
			Description: "Failed builds detected",
			Explanation: "Review recent build errors",
		})
		result.HealthStatus = "degraded"
	}

	// Check for pod issues
	for _, pod := range report.Pods {
		if pod.Status != "Running" {
			result.Issues = append(result.Issues, Issue{
				Severity:    "critical",
				Component:   "kubernetes",
				Description: pod.Name + " is " + pod.Status,
				Explanation: "Investigate pod logs",
			})
			result.HealthStatus = "critical"
		}
		if pod.Restarts > 5 {
			result.Issues = append(result.Issues, Issue{
				Severity:    "warning",
				Component:   "kubernetes",
				Description: pod.Name + " has excessive restarts",
				Explanation: "Check for OOM or crash loops",
			})
			if result.HealthStatus == "healthy" {
				result.HealthStatus = "degraded"
			}
		}
	}

	return result, nil
}

// AnalyzeBuildQuality assesses the quality of recent builds.
func (a *Analyzer) AnalyzeBuildQuality(report *collector.HealthReport) (*QualityResult, error) {
	total := report.BuildsShipped + report.BuildsFailed
	score := 0.0
	if total > 0 {
		score = float64(report.BuildsShipped) / float64(total)
	}
	return &QualityResult{
		Score:         score,
		TotalBuilds:   total,
		PassingBuilds: report.BuildsShipped,
	}, nil
}

// AnalyzeIdeaQuality assesses the quality of generated specs/ideas.
func (a *Analyzer) AnalyzeIdeaQuality(report *collector.HealthReport) (*IdeaQualityResult, error) {
	return &IdeaQualityResult{
		AvgScore:   report.AvgSpecScore,
		TotalSpecs: report.SpecsThisWeek,
	}, nil
}
