// Package optimizer analyzes cost efficiency and optimizes model usage
// across the factory pipeline. It reads stats from llm-router and build
// outcomes from the factory SQLite DB, then calculates cost-per-shipped-repo,
// wasted spend on failures, and recommends cheaper models where quality holds.
package optimizer

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"time"

	"github.com/timholm/factory-brain/internal/collector"
	"github.com/timholm/factory-brain/internal/config"
)

// ---------------------------------------------------------------------------
// Domain types
// ---------------------------------------------------------------------------

// CostReport is the full cost-efficiency snapshot returned by AnalyzeCosts.
type CostReport struct {
	TotalSpent     float64              `json:"total_spent"`
	TotalSaved     float64              `json:"total_saved"`
	CostPerShipped float64              `json:"cost_per_shipped"`
	CostPerFailed  float64              `json:"cost_per_failed"`
	WastedOnFailed float64              `json:"wasted_on_failed"`
	ByModel        map[string]ModelCost `json:"by_model"`
	ShipRate       float64              `json:"ship_rate"`
	TrendLastWeek  float64              `json:"trend_last_week"`

	// Internal bookkeeping used by OptimizeModelSelection / ProjectCosts.
	totalShipped int64
	totalFailed  int64
	dailyCosts   []dailyCost // last 30 days, newest last
}

// ModelCost tracks spend for a single model.
type ModelCost struct {
	Requests      int64   `json:"requests"`
	Cost          float64 `json:"cost"`
	AvgPerRequest float64 `json:"avg_per_request"`
}

// Recommendation is a single actionable cost-saving suggestion.
type Recommendation struct {
	Component        string  `json:"component"`
	CurrentModel     string  `json:"current_model"`
	SuggestedModel   string  `json:"suggested_model"`
	EstimatedSavings float64 `json:"estimated_savings"`
	Reason           string  `json:"reason"`
}

// Projection forecasts costs for an upcoming window.
type Projection struct {
	DaysAhead      int     `json:"days_ahead"`
	EstimatedSpend float64 `json:"estimated_spend"`
	EstimatedRepos int64   `json:"estimated_repos"`
	DailyRate      float64 `json:"daily_rate"`
}

// dailyCost is one row of the internal time-series.
type dailyCost struct {
	Date time.Time
	Cost float64
}

// ---------------------------------------------------------------------------
// llm-router API response shapes
// ---------------------------------------------------------------------------

type routerStatsResponse struct {
	TotalRequests int64                     `json:"total_requests"`
	TotalCost     float64                   `json:"total_cost"`
	TotalSaved    float64                   `json:"total_saved"`
	ByModel       map[string]routerModelRow `json:"by_model"`
}

type routerModelRow struct {
	Requests int64   `json:"requests"`
	Cost     float64 `json:"cost"`
}

// ---------------------------------------------------------------------------
// DB row shapes
// ---------------------------------------------------------------------------

type buildRow struct {
	Model  string
	Status string  // "shipped" | "failed" | …
	Cost   float64
}

type dailyCostRow struct {
	Day  time.Time
	Cost float64
}

// ---------------------------------------------------------------------------
// Interfaces for testing (allow injecting fakes)
// ---------------------------------------------------------------------------

// RouterClient fetches stats from llm-router.
type RouterClient interface {
	FetchStats() (*routerStatsResponse, error)
}

// BuildStore reads build outcomes from the database.
type BuildStore interface {
	FetchBuilds() ([]buildRow, error)
	FetchDailyCosts(days int) ([]dailyCostRow, error)
}

// ---------------------------------------------------------------------------
// Production implementations
// ---------------------------------------------------------------------------

type httpRouterClient struct {
	baseURL    string
	httpClient *http.Client
}

func newHTTPRouterClient(baseURL string) *httpRouterClient {
	return &httpRouterClient{
		baseURL:    baseURL,
		httpClient: &http.Client{Timeout: 10 * time.Second},
	}
}

func (c *httpRouterClient) FetchStats() (*routerStatsResponse, error) {
	resp, err := c.httpClient.Get(c.baseURL + "/api/stats")
	if err != nil {
		return nil, fmt.Errorf("router stats: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("router stats: HTTP %d", resp.StatusCode)
	}

	var out routerStatsResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("router stats decode: %w", err)
	}
	return &out, nil
}

type sqliteBuildStore struct {
	dbPath string
}

func newSQLiteBuildStore(dbPath string) *sqliteBuildStore {
	return &sqliteBuildStore{dbPath: dbPath}
}

func (s *sqliteBuildStore) openDB() (*sql.DB, error) {
	db, err := sql.Open("sqlite3", s.dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", s.dbPath, err)
	}
	return db, nil
}

func (s *sqliteBuildStore) FetchBuilds() ([]buildRow, error) {
	db, err := s.openDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()

	rows, err := db.Query(`
		SELECT COALESCE(model, 'unknown'), status, COALESCE(cost, 0)
		FROM builds
		WHERE created_at > datetime('now', '-30 days')
	`)
	if err != nil {
		return nil, fmt.Errorf("fetch builds: %w", err)
	}
	defer rows.Close()

	var out []buildRow
	for rows.Next() {
		var r buildRow
		if err := rows.Scan(&r.Model, &r.Status, &r.Cost); err != nil {
			return nil, fmt.Errorf("scan build: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *sqliteBuildStore) FetchDailyCosts(days int) ([]dailyCostRow, error) {
	db, err := s.openDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()

	rows, err := db.Query(`
		SELECT DATE(created_at) AS day, COALESCE(SUM(cost), 0) AS cost
		FROM builds
		WHERE created_at > datetime('now', ? || ' days')
		GROUP BY DATE(created_at)
		ORDER BY day ASC
	`, fmt.Sprintf("-%d", days))
	if err != nil {
		return nil, fmt.Errorf("fetch daily costs: %w", err)
	}
	defer rows.Close()

	var out []dailyCostRow
	for rows.Next() {
		var r dailyCostRow
		var dayStr string
		if err := rows.Scan(&dayStr, &r.Cost); err != nil {
			return nil, fmt.Errorf("scan daily cost: %w", err)
		}
		r.Day, _ = time.Parse("2006-01-02", dayStr)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// CostOptimizer — simple wrapper used by the monitor/analyzer pipeline
// ---------------------------------------------------------------------------

// CostOptimizer analyzes LLM spend and suggests optimizations.
// It wraps the lightweight path that works from a collector.HealthReport.
type CostOptimizer struct {
	cfg *config.Config
}

// NewCostOptimizer creates a new CostOptimizer.
func NewCostOptimizer(cfg *config.Config) *CostOptimizer {
	return &CostOptimizer{cfg: cfg}
}

// Analyze reviews router data from a health report and returns quick cost
// optimization suggestions. For deeper analysis use AnalyzeCosts.
func (co *CostOptimizer) Analyze(report *collector.HealthReport) (*CostReport, error) {
	cr := &CostReport{
		TotalSpent: report.RouterCostToday,
		ByModel:    make(map[string]ModelCost),
	}

	for model, count := range report.ModelDistribution {
		cr.ByModel[model] = ModelCost{
			Requests: int64(count),
		}
	}

	total := report.BuildsShipped + report.BuildsFailed
	if total > 0 {
		cr.ShipRate = float64(report.BuildsShipped) / float64(total)
	}
	cr.totalShipped = int64(report.BuildsShipped)
	cr.totalFailed = int64(report.BuildsFailed)

	return cr, nil
}

// ---------------------------------------------------------------------------
// Public API — deep analysis
// ---------------------------------------------------------------------------

// AnalyzeCosts gathers data from llm-router and the factory SQLite database,
// then returns a full cost-efficiency report.
func AnalyzeCosts(routerURL string, dbPath string) (*CostReport, error) {
	return analyzeCostsInternal(
		newHTTPRouterClient(routerURL),
		newSQLiteBuildStore(dbPath),
	)
}

// analyzeCostsInternal is the seam used by tests.
func analyzeCostsInternal(router RouterClient, store BuildStore) (*CostReport, error) {
	stats, err := router.FetchStats()
	if err != nil {
		return nil, err
	}

	builds, err := store.FetchBuilds()
	if err != nil {
		return nil, err
	}

	dailyCosts, err := store.FetchDailyCosts(30)
	if err != nil {
		return nil, err
	}

	report := &CostReport{
		TotalSpent: stats.TotalCost,
		TotalSaved: stats.TotalSaved,
		ByModel:    make(map[string]ModelCost),
	}

	// Populate per-model stats from router.
	for name, row := range stats.ByModel {
		avg := 0.0
		if row.Requests > 0 {
			avg = row.Cost / float64(row.Requests)
		}
		report.ByModel[name] = ModelCost{
			Requests:      row.Requests,
			Cost:          row.Cost,
			AvgPerRequest: avg,
		}
	}

	// Aggregate build outcomes.
	var shipped, failed int64
	var costShipped, costFailed float64
	for _, b := range builds {
		switch b.Status {
		case "shipped":
			shipped++
			costShipped += b.Cost
		default:
			failed++
			costFailed += b.Cost
		}
	}
	report.totalShipped = shipped
	report.totalFailed = failed

	total := shipped + failed
	if total > 0 {
		report.ShipRate = float64(shipped) / float64(total)
	}
	if shipped > 0 {
		report.CostPerShipped = costShipped / float64(shipped)
	}
	if failed > 0 {
		report.CostPerFailed = costFailed / float64(failed)
	}
	report.WastedOnFailed = costFailed

	// Daily cost series + weekly trend.
	for _, dc := range dailyCosts {
		report.dailyCosts = append(report.dailyCosts, dailyCost{
			Date: dc.Day,
			Cost: dc.Cost,
		})
	}
	report.TrendLastWeek = computeWeeklyTrend(report.dailyCosts)

	return report, nil
}

// computeWeeklyTrend returns the percentage change between the most recent
// 7-day window and the preceding 7-day window. Positive means costs rose.
func computeWeeklyTrend(series []dailyCost) float64 {
	if len(series) < 2 {
		return 0
	}

	now := series[len(series)-1].Date
	var thisWeek, lastWeek float64
	for _, d := range series {
		age := now.Sub(d.Date).Hours() / 24
		switch {
		case age < 7:
			thisWeek += d.Cost
		case age < 14:
			lastWeek += d.Cost
		}
	}
	if lastWeek == 0 {
		return 0
	}
	return ((thisWeek - lastWeek) / lastWeek) * 100
}

// ---------------------------------------------------------------------------
// Model optimization
// ---------------------------------------------------------------------------

// modelTier maps well-known model names to a cost tier (lower = cheaper).
var modelTier = map[string]int{
	"haiku":       1,
	"haiku-3.5":   1,
	"sonnet":      2,
	"sonnet-3.5":  2,
	"sonnet-4":    2,
	"opus":        3,
	"opus-4":      3,
	"gpt-4o-mini": 1,
	"gpt-4o":      2,
	"gpt-4-turbo": 3,
}

// cheaperAlternative returns the next-cheaper model for a given model.
var cheaperAlternative = map[string]string{
	"opus":        "sonnet",
	"opus-4":      "sonnet-4",
	"sonnet":      "haiku",
	"sonnet-3.5":  "haiku-3.5",
	"sonnet-4":    "haiku-3.5",
	"gpt-4-turbo": "gpt-4o",
	"gpt-4o":      "gpt-4o-mini",
}

// phaseMinTier defines the minimum model tier required for each pipeline
// phase. Phases tolerant of cheaper models have lower minimum tiers.
var phaseMinTier = map[string]int{
	"seo":      1, // keyword research, meta tags — Haiku is fine
	"readme":   1, // formatting docs
	"scaffold": 1, // boilerplate generation
	"code":     2, // main code generation needs at least Sonnet
	"review":   2, // code review
	"planning": 2, // architecture
	"debug":    3, // hard debugging benefits from Opus
}

// OptimizeModelSelection takes a cost report and returns concrete
// recommendations to save money without sacrificing quality.
func OptimizeModelSelection(report *CostReport) []Recommendation {
	if report == nil {
		return nil
	}

	var recs []Recommendation

	// Sort model names for deterministic output.
	models := make([]string, 0, len(report.ByModel))
	for m := range report.ByModel {
		models = append(models, m)
	}
	sort.Strings(models)

	for _, model := range models {
		mc := report.ByModel[model]
		tier, known := modelTier[model]
		if !known || tier <= 1 {
			continue // already cheapest or unknown
		}

		cheaper, hasCheaper := cheaperAlternative[model]
		if !hasCheaper {
			continue
		}

		// Check every phase that can tolerate a cheaper model.
		for phase, minTier := range phaseMinTier {
			if minTier >= tier {
				continue // this phase needs at least the current tier
			}

			cheaperTier := modelTier[cheaper]
			if cheaperTier < minTier {
				continue // the cheaper model is too weak for this phase
			}

			savings := estimateSavings(mc, tier, cheaperTier)
			if savings < 0.01 {
				continue
			}

			recs = append(recs, Recommendation{
				Component:      phase,
				CurrentModel:   model,
				SuggestedModel: cheaper,
				EstimatedSavings: savings,
				Reason: fmt.Sprintf(
					"%s phase can use %s instead of %s — saves %.0f%% with same quality",
					phase, cheaper, model,
					savingsPercent(tier, cheaperTier),
				),
			})
		}
	}

	// Sort by estimated savings descending — biggest wins first.
	sort.Slice(recs, func(i, j int) bool {
		return recs[i].EstimatedSavings > recs[j].EstimatedSavings
	})

	return recs
}

// estimateSavings approximates dollar savings by assuming cost scales roughly
// linearly with tier (tier 3 ~ 3x tier 1). This is a useful heuristic; the
// real ratios depend on token pricing, but it gets the right order of
// magnitude for recommendations.
func estimateSavings(mc ModelCost, currentTier, cheaperTier int) float64 {
	if currentTier == 0 {
		return 0
	}
	ratio := 1 - float64(cheaperTier)/float64(currentTier)
	return mc.Cost * ratio
}

func savingsPercent(currentTier, cheaperTier int) float64 {
	if currentTier == 0 {
		return 0
	}
	return (1 - float64(cheaperTier)/float64(currentTier)) * 100
}

// ---------------------------------------------------------------------------
// Projection
// ---------------------------------------------------------------------------

// ProjectCosts forecasts spend and repo output for the next daysAhead days
// based on the recent daily cost trend.
func ProjectCosts(report *CostReport, daysAhead int) *Projection {
	if report == nil || daysAhead <= 0 {
		return &Projection{DaysAhead: daysAhead}
	}

	dailyRate := avgDailyRate(report.dailyCosts)

	// Apply weekly trend as a daily compounding factor.
	weeklyPct := report.TrendLastWeek / 100
	dailyGrowth := math.Pow(1+weeklyPct, 1.0/7.0) - 1

	var totalSpend float64
	rate := dailyRate
	for d := 0; d < daysAhead; d++ {
		totalSpend += rate
		rate *= (1 + dailyGrowth)
	}

	// Estimate repos from average cost-per-shipped, if available.
	var estimatedRepos int64
	if report.CostPerShipped > 0 {
		estimatedRepos = int64(totalSpend * report.ShipRate / report.CostPerShipped)
	}

	return &Projection{
		DaysAhead:      daysAhead,
		EstimatedSpend: math.Round(totalSpend*100) / 100,
		EstimatedRepos: estimatedRepos,
		DailyRate:      math.Round(dailyRate*100) / 100,
	}
}

func avgDailyRate(series []dailyCost) float64 {
	if len(series) == 0 {
		return 0
	}
	var sum float64
	for _, d := range series {
		sum += d.Cost
	}
	return sum / float64(len(series))
}
