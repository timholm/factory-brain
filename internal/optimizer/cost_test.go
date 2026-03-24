package optimizer

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/timholm/factory-brain/internal/collector"
	"github.com/timholm/factory-brain/internal/config"
)

// ---------------------------------------------------------------------------
// Fake implementations for testing
// ---------------------------------------------------------------------------

type fakeRouter struct {
	stats *routerStatsResponse
	err   error
}

func (f *fakeRouter) FetchStats() (*routerStatsResponse, error) {
	return f.stats, f.err
}

type fakeStore struct {
	builds     []buildRow
	dailyCosts []dailyCostRow
	buildErr   error
	dailyErr   error
}

func (f *fakeStore) FetchBuilds() ([]buildRow, error) {
	return f.builds, f.buildErr
}

func (f *fakeStore) FetchDailyCosts(days int) ([]dailyCostRow, error) {
	return f.dailyCosts, f.dailyErr
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func daysAgo(n int) time.Time {
	return time.Now().AddDate(0, 0, -n).Truncate(24 * time.Hour)
}

func approxEqual(a, b, tolerance float64) bool {
	return math.Abs(a-b) < tolerance
}

// ---------------------------------------------------------------------------
// AnalyzeCosts (internal) tests
// ---------------------------------------------------------------------------

func TestAnalyzeCosts_Basic(t *testing.T) {
	router := &fakeRouter{
		stats: &routerStatsResponse{
			TotalRequests: 1000,
			TotalCost:     50.0,
			TotalSaved:    120.0,
			ByModel: map[string]routerModelRow{
				"sonnet": {Requests: 600, Cost: 30.0},
				"haiku":  {Requests: 400, Cost: 20.0},
			},
		},
	}

	store := &fakeStore{
		builds: []buildRow{
			{Model: "sonnet", Status: "shipped", Cost: 5.0},
			{Model: "sonnet", Status: "shipped", Cost: 4.0},
			{Model: "sonnet", Status: "failed", Cost: 3.0},
			{Model: "haiku", Status: "shipped", Cost: 1.0},
			{Model: "haiku", Status: "failed", Cost: 0.5},
		},
		dailyCosts: []dailyCostRow{
			{Day: daysAgo(10), Cost: 5.0},
			{Day: daysAgo(9), Cost: 4.5},
			{Day: daysAgo(8), Cost: 5.5},
			{Day: daysAgo(5), Cost: 6.0},
			{Day: daysAgo(3), Cost: 5.0},
			{Day: daysAgo(1), Cost: 7.0},
			{Day: daysAgo(0), Cost: 6.5},
		},
	}

	report, err := analyzeCostsInternal(router, store)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// TotalSpent / TotalSaved from router.
	if report.TotalSpent != 50.0 {
		t.Errorf("TotalSpent = %f, want 50.0", report.TotalSpent)
	}
	if report.TotalSaved != 120.0 {
		t.Errorf("TotalSaved = %f, want 120.0", report.TotalSaved)
	}

	// 3 shipped, 2 failed -> ShipRate = 0.6
	if !approxEqual(report.ShipRate, 0.6, 0.001) {
		t.Errorf("ShipRate = %f, want 0.6", report.ShipRate)
	}

	// CostPerShipped = (5+4+1)/3 = 3.333...
	if !approxEqual(report.CostPerShipped, 10.0/3.0, 0.01) {
		t.Errorf("CostPerShipped = %f, want ~3.33", report.CostPerShipped)
	}

	// CostPerFailed = (3+0.5)/2 = 1.75
	if !approxEqual(report.CostPerFailed, 1.75, 0.01) {
		t.Errorf("CostPerFailed = %f, want 1.75", report.CostPerFailed)
	}

	// WastedOnFailed = 3.5
	if !approxEqual(report.WastedOnFailed, 3.5, 0.01) {
		t.Errorf("WastedOnFailed = %f, want 3.5", report.WastedOnFailed)
	}

	// ByModel should have 2 entries.
	if len(report.ByModel) != 2 {
		t.Errorf("ByModel has %d entries, want 2", len(report.ByModel))
	}

	sonnet := report.ByModel["sonnet"]
	if sonnet.Requests != 600 {
		t.Errorf("sonnet requests = %d, want 600", sonnet.Requests)
	}
	if !approxEqual(sonnet.AvgPerRequest, 0.05, 0.001) {
		t.Errorf("sonnet avg = %f, want 0.05", sonnet.AvgPerRequest)
	}
}

func TestAnalyzeCosts_NoBuilds(t *testing.T) {
	router := &fakeRouter{
		stats: &routerStatsResponse{
			TotalRequests: 0,
			TotalCost:     0,
			TotalSaved:    0,
			ByModel:       map[string]routerModelRow{},
		},
	}
	store := &fakeStore{}

	report, err := analyzeCostsInternal(router, store)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if report.ShipRate != 0 {
		t.Errorf("ShipRate = %f, want 0", report.ShipRate)
	}
	if report.CostPerShipped != 0 {
		t.Errorf("CostPerShipped = %f, want 0", report.CostPerShipped)
	}
}

func TestAnalyzeCosts_RouterError(t *testing.T) {
	router := &fakeRouter{err: fmt.Errorf("connection refused")}
	store := &fakeStore{}

	_, err := analyzeCostsInternal(router, store)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestAnalyzeCosts_BuildStoreError(t *testing.T) {
	router := &fakeRouter{
		stats: &routerStatsResponse{ByModel: map[string]routerModelRow{}},
	}
	store := &fakeStore{buildErr: fmt.Errorf("db down")}

	_, err := analyzeCostsInternal(router, store)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestAnalyzeCosts_DailyCostError(t *testing.T) {
	router := &fakeRouter{
		stats: &routerStatsResponse{ByModel: map[string]routerModelRow{}},
	}
	store := &fakeStore{dailyErr: fmt.Errorf("db timeout")}

	_, err := analyzeCostsInternal(router, store)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestAnalyzeCosts_AllFailed(t *testing.T) {
	router := &fakeRouter{
		stats: &routerStatsResponse{
			TotalCost: 10.0,
			ByModel:   map[string]routerModelRow{},
		},
	}
	store := &fakeStore{
		builds: []buildRow{
			{Model: "sonnet", Status: "failed", Cost: 5.0},
			{Model: "sonnet", Status: "failed", Cost: 5.0},
		},
	}

	report, err := analyzeCostsInternal(router, store)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if report.ShipRate != 0 {
		t.Errorf("ShipRate = %f, want 0", report.ShipRate)
	}
	if report.CostPerShipped != 0 {
		t.Errorf("CostPerShipped = %f, want 0 (nothing shipped)", report.CostPerShipped)
	}
	if !approxEqual(report.WastedOnFailed, 10.0, 0.01) {
		t.Errorf("WastedOnFailed = %f, want 10.0", report.WastedOnFailed)
	}
}

// ---------------------------------------------------------------------------
// CostOptimizer.Analyze tests (lightweight path from HealthReport)
// ---------------------------------------------------------------------------

func TestCostOptimizer_Analyze(t *testing.T) {
	cfg := &config.Config{}
	co := NewCostOptimizer(cfg)

	hr := &collector.HealthReport{
		RouterRequests:    500,
		RouterCostToday:   12.50,
		BuildsShipped:     8,
		BuildsFailed:      2,
		ModelDistribution: map[string]int{"sonnet": 300, "haiku": 200},
	}

	report, err := co.Analyze(hr)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if report.TotalSpent != 12.50 {
		t.Errorf("TotalSpent = %f, want 12.50", report.TotalSpent)
	}
	if !approxEqual(report.ShipRate, 0.8, 0.001) {
		t.Errorf("ShipRate = %f, want 0.8", report.ShipRate)
	}
	if len(report.ByModel) != 2 {
		t.Errorf("ByModel has %d entries, want 2", len(report.ByModel))
	}
}

func TestCostOptimizer_AnalyzeZeroBuilds(t *testing.T) {
	co := NewCostOptimizer(&config.Config{})
	hr := &collector.HealthReport{
		ModelDistribution: map[string]int{},
	}

	report, err := co.Analyze(hr)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report.ShipRate != 0 {
		t.Errorf("ShipRate = %f, want 0", report.ShipRate)
	}
}

// ---------------------------------------------------------------------------
// Weekly trend tests
// ---------------------------------------------------------------------------

func TestComputeWeeklyTrend(t *testing.T) {
	// Last week total: 3.0+4.0+5.0 = 12.0 (days 8-13)
	// This week total: 6.0+7.0+8.0 = 21.0 (days 1-5)
	// Change: (21-12)/12*100 = 75%
	series := []dailyCost{
		{Date: daysAgo(13), Cost: 3.0},
		{Date: daysAgo(10), Cost: 4.0},
		{Date: daysAgo(8), Cost: 5.0},
		{Date: daysAgo(5), Cost: 6.0},
		{Date: daysAgo(3), Cost: 7.0},
		{Date: daysAgo(0), Cost: 8.0},
	}

	trend := computeWeeklyTrend(series)
	if !approxEqual(trend, 75.0, 0.1) {
		t.Errorf("trend = %f, want ~75.0", trend)
	}
}

func TestComputeWeeklyTrend_EmptySeries(t *testing.T) {
	if trend := computeWeeklyTrend(nil); trend != 0 {
		t.Errorf("trend = %f, want 0", trend)
	}
}

func TestComputeWeeklyTrend_OnlyThisWeek(t *testing.T) {
	series := []dailyCost{
		{Date: daysAgo(2), Cost: 5.0},
		{Date: daysAgo(0), Cost: 5.0},
	}
	// No last-week data -> trend should be 0.
	if trend := computeWeeklyTrend(series); trend != 0 {
		t.Errorf("trend = %f, want 0", trend)
	}
}

func TestComputeWeeklyTrend_CostsDecreasing(t *testing.T) {
	series := []dailyCost{
		{Date: daysAgo(12), Cost: 20.0}, // last week
		{Date: daysAgo(10), Cost: 20.0}, // last week
		{Date: daysAgo(5), Cost: 10.0},  // this week
		{Date: daysAgo(2), Cost: 10.0},  // this week
		{Date: daysAgo(0), Cost: 10.0},  // this week (newest)
	}

	trend := computeWeeklyTrend(series)
	// This week = 30, last week = 40 -> -25%
	if !approxEqual(trend, -25.0, 0.1) {
		t.Errorf("trend = %f, want ~-25.0", trend)
	}
}

// ---------------------------------------------------------------------------
// OptimizeModelSelection tests
// ---------------------------------------------------------------------------

func TestOptimizeModelSelection_SonnetToHaiku(t *testing.T) {
	report := &CostReport{
		ByModel: map[string]ModelCost{
			"sonnet": {Requests: 1000, Cost: 50.0, AvgPerRequest: 0.05},
		},
	}

	recs := OptimizeModelSelection(report)
	if len(recs) == 0 {
		t.Fatal("expected at least one recommendation")
	}

	// There should be a recommendation for the SEO phase.
	found := false
	for _, r := range recs {
		if r.Component == "seo" && r.CurrentModel == "sonnet" && r.SuggestedModel == "haiku" {
			found = true
			if r.EstimatedSavings <= 0 {
				t.Errorf("expected positive savings, got %f", r.EstimatedSavings)
			}
			break
		}
	}
	if !found {
		t.Error("expected SEO phase recommendation for sonnet -> haiku")
	}
}

func TestOptimizeModelSelection_OpusDowngrade(t *testing.T) {
	report := &CostReport{
		ByModel: map[string]ModelCost{
			"opus": {Requests: 500, Cost: 100.0, AvgPerRequest: 0.20},
		},
	}

	recs := OptimizeModelSelection(report)
	if len(recs) == 0 {
		t.Fatal("expected recommendations for opus")
	}

	// Opus can be downgraded for multiple phases.
	components := make(map[string]bool)
	for _, r := range recs {
		if r.CurrentModel == "opus" {
			components[r.Component] = true
		}
	}

	// At minimum, seo/readme/scaffold should suggest downgrade from opus.
	for _, phase := range []string{"seo", "readme", "scaffold"} {
		if !components[phase] {
			t.Errorf("expected recommendation for %s phase", phase)
		}
	}
}

func TestOptimizeModelSelection_OpusForCodePhase(t *testing.T) {
	report := &CostReport{
		ByModel: map[string]ModelCost{
			"opus": {Requests: 500, Cost: 100.0, AvgPerRequest: 0.20},
		},
	}

	recs := OptimizeModelSelection(report)

	// Opus -> sonnet should be recommended for code/review/planning phases.
	for _, r := range recs {
		if r.CurrentModel == "opus" && r.Component == "code" && r.SuggestedModel == "sonnet" {
			return // found it
		}
	}
	t.Error("expected opus -> sonnet recommendation for code phase")
}

func TestOptimizeModelSelection_AlreadyCheapest(t *testing.T) {
	report := &CostReport{
		ByModel: map[string]ModelCost{
			"haiku": {Requests: 1000, Cost: 5.0, AvgPerRequest: 0.005},
		},
	}

	recs := OptimizeModelSelection(report)
	if len(recs) != 0 {
		t.Errorf("expected no recommendations for haiku, got %d", len(recs))
	}
}

func TestOptimizeModelSelection_NilReport(t *testing.T) {
	recs := OptimizeModelSelection(nil)
	if recs != nil {
		t.Errorf("expected nil, got %v", recs)
	}
}

func TestOptimizeModelSelection_UnknownModel(t *testing.T) {
	report := &CostReport{
		ByModel: map[string]ModelCost{
			"llama-70b": {Requests: 200, Cost: 10.0, AvgPerRequest: 0.05},
		},
	}

	recs := OptimizeModelSelection(report)
	if len(recs) != 0 {
		t.Errorf("expected no recommendations for unknown model, got %d", len(recs))
	}
}

func TestOptimizeModelSelection_SortedBySavings(t *testing.T) {
	report := &CostReport{
		ByModel: map[string]ModelCost{
			"opus":   {Requests: 500, Cost: 100.0, AvgPerRequest: 0.20},
			"sonnet": {Requests: 1000, Cost: 50.0, AvgPerRequest: 0.05},
		},
	}

	recs := OptimizeModelSelection(report)
	for i := 1; i < len(recs); i++ {
		if recs[i].EstimatedSavings > recs[i-1].EstimatedSavings {
			t.Errorf("recommendations not sorted by savings desc: [%d]=%f > [%d]=%f",
				i, recs[i].EstimatedSavings, i-1, recs[i-1].EstimatedSavings)
		}
	}
}

func TestOptimizeModelSelection_EmptyByModel(t *testing.T) {
	report := &CostReport{
		ByModel: map[string]ModelCost{},
	}
	recs := OptimizeModelSelection(report)
	if len(recs) != 0 {
		t.Errorf("expected 0 recommendations for empty model map, got %d", len(recs))
	}
}

// ---------------------------------------------------------------------------
// ProjectCosts tests
// ---------------------------------------------------------------------------

func TestProjectCosts_BasicProjection(t *testing.T) {
	report := &CostReport{
		CostPerShipped: 3.33,
		ShipRate:       0.6,
		TrendLastWeek:  0, // flat trend
		dailyCosts: []dailyCost{
			{Date: daysAgo(4), Cost: 10.0},
			{Date: daysAgo(3), Cost: 10.0},
			{Date: daysAgo(2), Cost: 10.0},
			{Date: daysAgo(1), Cost: 10.0},
			{Date: daysAgo(0), Cost: 10.0},
		},
	}

	proj := ProjectCosts(report, 30)

	if proj.DaysAhead != 30 {
		t.Errorf("DaysAhead = %d, want 30", proj.DaysAhead)
	}

	// With 0 trend and $10/day avg, 30 days = $300.
	if !approxEqual(proj.EstimatedSpend, 300.0, 1.0) {
		t.Errorf("EstimatedSpend = %f, want ~300.0", proj.EstimatedSpend)
	}

	if proj.DailyRate != 10.0 {
		t.Errorf("DailyRate = %f, want 10.0", proj.DailyRate)
	}

	// EstimatedRepos = 300 * 0.6 / 3.33 ~ 54
	if proj.EstimatedRepos < 50 || proj.EstimatedRepos > 60 {
		t.Errorf("EstimatedRepos = %d, want ~54", proj.EstimatedRepos)
	}
}

func TestProjectCosts_WithGrowth(t *testing.T) {
	report := &CostReport{
		CostPerShipped: 5.0,
		ShipRate:       0.8,
		TrendLastWeek:  100, // doubling each week
		dailyCosts: []dailyCost{
			{Date: daysAgo(2), Cost: 10.0},
			{Date: daysAgo(1), Cost: 10.0},
			{Date: daysAgo(0), Cost: 10.0},
		},
	}

	proj := ProjectCosts(report, 7)

	// With 100% weekly growth, spend should be well above 7*10=70.
	if proj.EstimatedSpend <= 70 {
		t.Errorf("EstimatedSpend = %f, expected > 70 with 100%% weekly growth", proj.EstimatedSpend)
	}
}

func TestProjectCosts_NilReport(t *testing.T) {
	proj := ProjectCosts(nil, 30)
	if proj.DaysAhead != 30 {
		t.Errorf("DaysAhead = %d, want 30", proj.DaysAhead)
	}
	if proj.EstimatedSpend != 0 {
		t.Errorf("EstimatedSpend = %f, want 0", proj.EstimatedSpend)
	}
}

func TestProjectCosts_ZeroDays(t *testing.T) {
	report := &CostReport{
		dailyCosts: []dailyCost{{Date: daysAgo(0), Cost: 10.0}},
	}

	proj := ProjectCosts(report, 0)
	if proj.EstimatedSpend != 0 {
		t.Errorf("EstimatedSpend = %f, want 0 for 0 days", proj.EstimatedSpend)
	}
}

func TestProjectCosts_NoCostPerShipped(t *testing.T) {
	report := &CostReport{
		CostPerShipped: 0, // no shipped repos yet
		ShipRate:       0,
		dailyCosts: []dailyCost{
			{Date: daysAgo(0), Cost: 10.0},
		},
	}

	proj := ProjectCosts(report, 7)
	if proj.EstimatedRepos != 0 {
		t.Errorf("EstimatedRepos = %d, want 0 when CostPerShipped is 0", proj.EstimatedRepos)
	}
}

func TestProjectCosts_NegativeDays(t *testing.T) {
	report := &CostReport{
		dailyCosts: []dailyCost{{Date: daysAgo(0), Cost: 10.0}},
	}
	proj := ProjectCosts(report, -5)
	if proj.EstimatedSpend != 0 {
		t.Errorf("EstimatedSpend = %f, want 0 for negative days", proj.EstimatedSpend)
	}
}

// ---------------------------------------------------------------------------
// estimateSavings / savingsPercent unit tests
// ---------------------------------------------------------------------------

func TestEstimateSavings(t *testing.T) {
	mc := ModelCost{Cost: 100.0}

	// Tier 3 -> Tier 2: saves 1/3 ~ 33.33
	s := estimateSavings(mc, 3, 2)
	if !approxEqual(s, 33.33, 0.1) {
		t.Errorf("savings = %f, want ~33.33", s)
	}

	// Tier 2 -> Tier 1: saves 1/2 = 50
	s = estimateSavings(mc, 2, 1)
	if !approxEqual(s, 50.0, 0.01) {
		t.Errorf("savings = %f, want 50.0", s)
	}

	// Zero tier -> 0
	s = estimateSavings(mc, 0, 0)
	if s != 0 {
		t.Errorf("savings = %f, want 0 for zero tier", s)
	}
}

func TestSavingsPercent(t *testing.T) {
	// Tier 3 -> Tier 1: ~66.7%
	pct := savingsPercent(3, 1)
	if !approxEqual(pct, 66.67, 0.1) {
		t.Errorf("pct = %f, want ~66.67", pct)
	}

	// Zero tier -> 0
	pct = savingsPercent(0, 0)
	if pct != 0 {
		t.Errorf("pct = %f, want 0 for zero tier", pct)
	}
}

// ---------------------------------------------------------------------------
// avgDailyRate
// ---------------------------------------------------------------------------

func TestAvgDailyRate_Empty(t *testing.T) {
	if r := avgDailyRate(nil); r != 0 {
		t.Errorf("avgDailyRate(nil) = %f, want 0", r)
	}
}

func TestAvgDailyRate(t *testing.T) {
	series := []dailyCost{
		{Cost: 10}, {Cost: 20}, {Cost: 30},
	}
	if r := avgDailyRate(series); !approxEqual(r, 20.0, 0.01) {
		t.Errorf("avgDailyRate = %f, want 20.0", r)
	}
}
