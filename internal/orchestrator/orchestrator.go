package orchestrator

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/timholm/factory-brain/internal/analyzer"
	"github.com/timholm/factory-brain/internal/collector"
	"github.com/timholm/factory-brain/internal/config"
	"github.com/timholm/factory-brain/internal/fixer"
	"github.com/timholm/factory-brain/internal/improver"
	"github.com/timholm/factory-brain/internal/optimizer"
	"github.com/timholm/factory-brain/internal/reporter"
)

// CycleReport is the complete result of one orchestration cycle.
type CycleReport struct {
	StartTime       time.Time
	EndTime         time.Time
	HealthStatus    string  // "healthy", "degraded", "critical"
	IssuesFound     int
	FixesApplied    int
	FixesSucceeded  int
	QualityScore    float64
	CostReport      string
	Recommendations []string
	Errors          []string // non-fatal errors from individual steps
}

// Orchestrator runs the daily improvement cycle, tying all factory-brain
// components together. Each step is independent — if one fails, the
// others still run.
type Orchestrator struct {
	config    *config.Config
	collector *collector.Collector
	analyzer  *analyzer.Analyzer
	fixer     *fixer.Fixer
	costOpt   *optimizer.CostOptimizer
	promptImp *improver.PromptImprover
	logger    *log.Logger
}

// New creates a new Orchestrator with all sub-components initialized.
func New(cfg *config.Config) *Orchestrator {
	logger := log.New(os.Stderr, "[orchestrator] ", log.LstdFlags|log.Lmsgprefix)
	return &Orchestrator{
		config:    cfg,
		collector: collector.New(cfg),
		analyzer:  analyzer.New(cfg),
		fixer:     fixer.New(cfg, cfg.DryRun),
		costOpt:   optimizer.NewCostOptimizer(cfg),
		promptImp: improver.NewPromptImprover(cfg),
		logger:    logger,
	}
}

// RunCycle executes one complete improvement cycle. Each step is wrapped in
// a recover so a panic in one step does not kill the entire cycle.
func (o *Orchestrator) RunCycle() *CycleReport {
	report := &CycleReport{
		StartTime:    time.Now().UTC(),
		HealthStatus: "healthy",
	}

	o.logger.Println("cycle starting")

	// Step 1: Collect health data
	var health *collector.HealthReport
	o.runStep(report, "collect", func() error {
		var err error
		health, err = o.collector.Collect()
		if err != nil {
			return fmt.Errorf("collect: %w", err)
		}
		o.logger.Printf("collected health data: %d pods, %d build errors",
			len(health.Pods), len(health.RecentErrors))
		return nil
	})

	// All subsequent steps depend on health data
	if health == nil {
		report.HealthStatus = "critical"
		report.EndTime = time.Now().UTC()
		o.logger.Println("cycle aborted: no health data")
		return report
	}

	// Step 2: Run diagnostics
	var diag *analyzer.DiagnosticResult
	o.runStep(report, "diagnostics", func() error {
		var err error
		diag, err = o.analyzer.RunDiagnostics(health)
		if err != nil {
			return fmt.Errorf("diagnostics: %w", err)
		}
		report.HealthStatus = diag.HealthStatus
		report.IssuesFound = len(diag.Issues)
		o.logger.Printf("diagnostics: status=%s issues=%d", diag.HealthStatus, len(diag.Issues))
		return nil
	})

	// Step 3: Apply auto-fixes
	var fixResults []fixer.FixResult
	if diag != nil && len(diag.Issues) > 0 {
		o.runStep(report, "auto-fix", func() error {
			fixResults = o.fixer.ApplyAll(diag.Issues)
			report.FixesApplied = len(fixResults)
			succeeded := 0
			for _, fr := range fixResults {
				if fr.Success {
					succeeded++
				}
			}
			report.FixesSucceeded = succeeded
			o.logger.Printf("auto-fix: applied=%d succeeded=%d failed=%d",
				len(fixResults), succeeded, len(fixResults)-succeeded)
			return nil
		})
	}

	// Step 4: Analyze build quality
	var qualityResult *analyzer.QualityResult
	o.runStep(report, "build-quality", func() error {
		var err error
		qualityResult, err = o.analyzer.AnalyzeBuildQuality(health)
		if err != nil {
			return fmt.Errorf("build-quality: %w", err)
		}
		report.QualityScore = qualityResult.Score
		if len(qualityResult.Issues) > 0 {
			report.Recommendations = append(report.Recommendations, qualityResult.Issues...)
		}
		o.logger.Printf("build quality: score=%.2f (%d/%d passing)",
			qualityResult.Score, qualityResult.PassingBuilds, qualityResult.TotalBuilds)
		return nil
	})

	// Step 5: Analyze idea quality
	o.runStep(report, "idea-quality", func() error {
		ideas, err := o.analyzer.AnalyzeIdeaQuality(health)
		if err != nil {
			return fmt.Errorf("idea-quality: %w", err)
		}
		if len(ideas.Recommendations) > 0 {
			report.Recommendations = append(report.Recommendations, ideas.Recommendations...)
		}
		o.logger.Printf("idea quality: avg_score=%.2f specs_this_week=%d",
			ideas.AvgScore, ideas.TotalSpecs)
		return nil
	})

	// Step 6: Optimize costs
	var costResult *optimizer.CostReport
	o.runStep(report, "cost-optimization", func() error {
		var err error
		costResult, err = o.costOpt.Analyze(health)
		if err != nil {
			return fmt.Errorf("cost-optimization: %w", err)
		}
		report.CostReport = fmt.Sprintf("Total LLM cost today: $%.4f (ship rate: %.0f%%)",
			costResult.TotalSpent, costResult.ShipRate*100)

		// Get model optimization recommendations
		recs := optimizer.OptimizeModelSelection(costResult)
		for _, rec := range recs {
			report.Recommendations = append(report.Recommendations,
				fmt.Sprintf("[cost] %s", rec.Reason))
		}
		o.logger.Printf("cost: $%.4f spent, %d optimization recommendations",
			costResult.TotalSpent, len(recs))
		return nil
	})

	// Step 7: Suggest prompt improvements
	o.runStep(report, "prompt-improvement", func() error {
		suggestions, err := o.promptImp.Suggest(health)
		if err != nil {
			return fmt.Errorf("prompt-improvement: %w", err)
		}
		for _, s := range suggestions {
			report.Recommendations = append(report.Recommendations,
				fmt.Sprintf("[%s] %s", s.Component, s.Rationale))
		}
		o.logger.Printf("prompt suggestions: %d", len(suggestions))
		return nil
	})

	// Step 8: Generate daily report
	o.runStep(report, "report", func() error {
		// Build the reporter-compatible structs from our cycle data
		builds := &reporter.BuildStats{
			BuildsAttempted: health.BuildsShipped + health.BuildsFailed,
			BuildsShipped:   health.BuildsShipped,
			BuildsFailed:    health.BuildsFailed,
			SpecsGenerated:  health.SpecsToday,
		}

		var qualityReport *reporter.QualityReport
		if qualityResult != nil {
			qualityReport = &reporter.QualityReport{
				AverageScore: qualityResult.Score * 100, // convert 0-1 to 0-100
				TotalRepos:   qualityResult.TotalBuilds,
			}
		}

		var costRpt *reporter.CostReport
		if costResult != nil {
			costRpt = &reporter.CostReport{
				TotalSpent:     costResult.TotalSpent,
				CostPerShipped: costResult.CostPerShipped,
				WastedOnFails:  costResult.WastedOnFailed,
			}
		}

		var fixes []reporter.Fix
		for _, fr := range fixResults {
			result := "failed"
			if fr.Success {
				result = "fixed"
			}
			if fr.DryRun {
				result = "dry-run"
			}
			fixes = append(fixes, reporter.Fix{
				Severity:  fr.Issue.Severity,
				Component: fr.Issue.Component,
				Issue:     fr.Issue.Description,
				FixAction: fr.Command,
				Result:    result,
			})
		}

		content := reporter.GenerateReport(health, builds, qualityReport, costRpt, fixes)
		path, err := reporter.SaveReport(content, o.config.ReportsDir)
		if err != nil {
			return fmt.Errorf("report: %w", err)
		}
		o.logger.Printf("report written to %s", path)
		return nil
	})

	report.EndTime = time.Now().UTC()
	o.logger.Printf("cycle complete: duration=%s status=%s issues=%d fixes=%d/%d quality=%.2f",
		report.EndTime.Sub(report.StartTime).Round(time.Millisecond),
		report.HealthStatus, report.IssuesFound,
		report.FixesSucceeded, report.FixesApplied,
		report.QualityScore)

	return report
}

// RunLoop runs the improvement cycle every 6 hours until the context is cancelled.
func (o *Orchestrator) RunLoop(ctx context.Context) {
	const interval = 6 * time.Hour

	o.logger.Println("starting orchestration loop (interval: 6h)")

	// Run immediately on start
	o.RunCycle()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			o.logger.Println("orchestration loop stopped")
			return
		case <-ticker.C:
			o.RunCycle()
		}
	}
}

// runStep executes fn inside a deferred recover. If fn returns an error or
// panics, the error is appended to the cycle report but execution continues.
func (o *Orchestrator) runStep(report *CycleReport, name string, fn func() error) {
	defer func() {
		if r := recover(); r != nil {
			errMsg := fmt.Sprintf("panic in %s: %v", name, r)
			o.logger.Printf("ERROR: %s", errMsg)
			report.Errors = append(report.Errors, errMsg)
		}
	}()

	if err := fn(); err != nil {
		o.logger.Printf("ERROR: %s: %v", name, err)
		report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", name, err))
	}
}
