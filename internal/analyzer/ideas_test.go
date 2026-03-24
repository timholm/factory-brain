package analyzer

import (
	"math"
	"testing"
	"time"
)

func TestCorrelateIdeasToOutcomes_Empty(t *testing.T) {
	correlations := CorrelateIdeasToOutcomes(nil, nil)
	if len(correlations) == 0 {
		t.Fatal("expected bucket correlations even with empty input")
	}
	// Should still have empty buckets for estimated_lines and repo_count
	for _, c := range correlations {
		if c.SampleSize != 0 {
			t.Errorf("expected sample size 0 for empty input, got %d for %s/%s", c.SampleSize, c.Dimension, c.Value)
		}
	}
}

func makeTestData() ([]Idea, []Build) {
	now := time.Now()

	ideas := []Idea{
		{ID: 1, Title: "Go linter", Category: "cs.SE", Language: "go", EstimatedLines: 2000, RepoCount: 5, Score: 0.8, CreatedAt: now},
		{ID: 2, Title: "Rust compiler plugin", Category: "cs.PL", Language: "rust", EstimatedLines: 8000, RepoCount: 2, Score: 0.7, CreatedAt: now},
		{ID: 3, Title: "Python ML tool", Category: "cs.AI", Language: "python", EstimatedLines: 4000, RepoCount: 8, Score: 0.9, CreatedAt: now},
		{ID: 4, Title: "Go API gateway", Category: "cs.SE", Language: "go", EstimatedLines: 3500, RepoCount: 6, Score: 0.85, CreatedAt: now},
		{ID: 5, Title: "Rust web framework", Category: "cs.SE", Language: "rust", EstimatedLines: 12000, RepoCount: 1, Score: 0.6, CreatedAt: now},
		{ID: 6, Title: "Go CLI tool", Category: "cs.SE", Language: "go", EstimatedLines: 1500, RepoCount: 3, Score: 0.75, CreatedAt: now},
		{ID: 7, Title: "Python data pipeline", Category: "cs.AI", Language: "python", EstimatedLines: 5500, RepoCount: 7, Score: 0.82, CreatedAt: now},
		{ID: 8, Title: "Go test framework", Category: "cs.SE", Language: "go", EstimatedLines: 2500, RepoCount: 4, Score: 0.78, CreatedAt: now},
		{ID: 9, Title: "No build idea", Category: "cs.CR", Language: "go", EstimatedLines: 1000, RepoCount: 0, Score: 0.5, CreatedAt: now},
		{ID: 10, Title: "Another orphan", Category: "cs.CR", Language: "python", EstimatedLines: 3000, RepoCount: 2, Score: 0.55, CreatedAt: now},
	}

	builds := []Build{
		{ID: 1, IdeaID: 1, RepoName: "go-linter", Status: "shipped", Stage: "deploy", StartedAt: now, FinishedAt: now},
		{ID: 2, IdeaID: 2, RepoName: "rust-compiler-plugin", Status: "failed", Stage: "build", ErrorLog: "compile error", StartedAt: now, FinishedAt: now},
		{ID: 3, IdeaID: 3, RepoName: "python-ml-tool", Status: "shipped", Stage: "deploy", StartedAt: now, FinishedAt: now},
		{ID: 4, IdeaID: 4, RepoName: "go-api-gw", Status: "shipped", Stage: "deploy", StartedAt: now, FinishedAt: now},
		{ID: 5, IdeaID: 5, RepoName: "rust-web-fw", Status: "failed", Stage: "test", ErrorLog: "test timeout", StartedAt: now, FinishedAt: now},
		{ID: 6, IdeaID: 6, RepoName: "go-cli", Status: "shipped", Stage: "deploy", StartedAt: now, FinishedAt: now},
		{ID: 7, IdeaID: 7, RepoName: "python-data", Status: "failed", Stage: "build", ErrorLog: "dependency error", StartedAt: now, FinishedAt: now},
		{ID: 8, IdeaID: 8, RepoName: "go-test-fw", Status: "shipped", Stage: "deploy", StartedAt: now, FinishedAt: now},
	}

	return ideas, builds
}

func TestCorrelateIdeasToOutcomes_Categories(t *testing.T) {
	ideas, builds := makeTestData()
	correlations := CorrelateIdeasToOutcomes(ideas, builds)

	catCorr := filterCorrelations(correlations, "category")
	if len(catCorr) == 0 {
		t.Fatal("expected category correlations")
	}

	// cs.SE has 5 builds: IDs 1,4,5,6,8. Shipped: 1,4,6,8 = 4. Failed: 5. Rate = 4/5 = 0.8
	seStat := findCorrelation(catCorr, "cs.SE")
	if seStat == nil {
		t.Fatal("expected cs.SE correlation")
	}
	if seStat.SampleSize != 5 {
		t.Errorf("cs.SE sample size: want 5, got %d", seStat.SampleSize)
	}
	if math.Abs(seStat.SuccessRate-0.8) > 0.01 {
		t.Errorf("cs.SE success rate: want 0.8, got %.2f", seStat.SuccessRate)
	}
	if !seStat.Significant {
		t.Error("cs.SE should be significant (n=5 >= 3)")
	}

	// cs.PL has 1 build (ID 2), failed. Rate = 0.
	plStat := findCorrelation(catCorr, "cs.PL")
	if plStat == nil {
		t.Fatal("expected cs.PL correlation")
	}
	if plStat.Significant {
		t.Error("cs.PL should not be significant (n=1 < 3)")
	}
}

func TestCorrelateIdeasToOutcomes_Languages(t *testing.T) {
	ideas, builds := makeTestData()
	correlations := CorrelateIdeasToOutcomes(ideas, builds)

	langCorr := filterCorrelations(correlations, "language")

	// Go: ideas 1,4,5,6,8 -> wait, idea 5 is rust. Go ideas that have builds: 1,4,6,8. All shipped. Rate = 1.0
	goStat := findCorrelation(langCorr, "go")
	if goStat == nil {
		t.Fatal("expected go correlation")
	}
	if goStat.SampleSize != 4 {
		t.Errorf("go sample size: want 4, got %d", goStat.SampleSize)
	}
	if math.Abs(goStat.SuccessRate-1.0) > 0.01 {
		t.Errorf("go success rate: want 1.0, got %.2f", goStat.SuccessRate)
	}

	// Rust: ideas 2,5. Both failed. Rate = 0.
	rustStat := findCorrelation(langCorr, "rust")
	if rustStat == nil {
		t.Fatal("expected rust correlation")
	}
	if rustStat.SampleSize != 2 {
		t.Errorf("rust sample size: want 2, got %d", rustStat.SampleSize)
	}
	if rustStat.SuccessRate != 0 {
		t.Errorf("rust success rate: want 0, got %.2f", rustStat.SuccessRate)
	}
}

func TestCorrelateIdeasToOutcomes_ComplexityBuckets(t *testing.T) {
	ideas, builds := makeTestData()
	correlations := CorrelateIdeasToOutcomes(ideas, builds)

	lineCorr := filterCorrelations(correlations, "estimated_lines")

	// 1000-3000: ideas 1(2000, shipped), 6(1500, shipped), 8(2500, shipped) -> 3/3 = 1.0
	b1k := findCorrelation(lineCorr, "1000-3000")
	if b1k == nil {
		t.Fatal("expected 1000-3000 correlation")
	}
	if b1k.SampleSize != 3 {
		t.Errorf("1000-3000 sample size: want 3, got %d", b1k.SampleSize)
	}
	if math.Abs(b1k.SuccessRate-1.0) > 0.01 {
		t.Errorf("1000-3000 success rate: want 1.0, got %.2f", b1k.SuccessRate)
	}

	// 3000-5000: ideas 4(3500, shipped), 3(4000, shipped) -> 2/2 = 1.0
	b3k := findCorrelation(lineCorr, "3000-5000")
	if b3k == nil {
		t.Fatal("expected 3000-5000 correlation")
	}
	if b3k.SampleSize != 2 {
		t.Errorf("3000-5000 sample size: want 2, got %d", b3k.SampleSize)
	}

	// 10000+: idea 5 (12000, failed) -> 0/1 = 0.0
	b10k := findCorrelation(lineCorr, "10000+")
	if b10k == nil {
		t.Fatal("expected 10000+ correlation")
	}
	if b10k.SampleSize != 1 {
		t.Errorf("10000+ sample size: want 1, got %d", b10k.SampleSize)
	}
}

func TestCorrelateIdeasToOutcomes_RepoCount(t *testing.T) {
	ideas, builds := makeTestData()
	correlations := CorrelateIdeasToOutcomes(ideas, builds)

	repoCorr := filterCorrelations(correlations, "repo_count")

	// 4-10: ideas 1(5, shipped), 3(8, shipped), 4(6, shipped), 7(7, failed), 8(4, shipped) -> 4/5 = 0.8
	b4 := findCorrelation(repoCorr, "4-10")
	if b4 == nil {
		t.Fatal("expected 4-10 correlation")
	}
	if b4.SampleSize != 5 {
		t.Errorf("4-10 sample size: want 5, got %d", b4.SampleSize)
	}
	if math.Abs(b4.SuccessRate-0.8) > 0.01 {
		t.Errorf("4-10 success rate: want 0.8, got %.2f", b4.SuccessRate)
	}
}

func TestCorrelateIdeasToOutcomes_UnmatchedIdeasIgnored(t *testing.T) {
	ideas, builds := makeTestData()
	// Ideas 9 and 10 have no builds -- they should not appear in any correlation
	correlations := CorrelateIdeasToOutcomes(ideas, builds)

	totalSamples := 0
	for _, c := range correlations {
		if c.Dimension == "category" || c.Dimension == "language" {
			totalSamples += c.SampleSize
		}
	}
	// 8 matched pairs, counted once per category and once per language = 16
	if totalSamples != 16 {
		t.Errorf("total category+language samples: want 16, got %d", totalSamples)
	}
}

func TestBuildAnalysis(t *testing.T) {
	ideas, builds := makeTestData()
	correlations := CorrelateIdeasToOutcomes(ideas, builds)
	analysis := buildAnalysis(ideas, builds, correlations)

	if analysis.TotalIdeas != 10 {
		t.Errorf("TotalIdeas: want 10, got %d", analysis.TotalIdeas)
	}
	if analysis.DeliveredToFactory != 8 {
		t.Errorf("DeliveredToFactory: want 8, got %d", analysis.DeliveredToFactory)
	}
	if analysis.BuiltSuccessfully != 5 {
		t.Errorf("BuiltSuccessfully: want 5, got %d", analysis.BuiltSuccessfully)
	}
	// 3 failed out of 8 completed -> 0.375
	expectedFailRate := 3.0 / 8.0
	if math.Abs(analysis.BuildFailureRate-expectedFailRate) > 0.01 {
		t.Errorf("BuildFailureRate: want %.3f, got %.3f", expectedFailRate, analysis.BuildFailureRate)
	}

	// Best category should be cs.SE (0.8 ship rate, significant)
	if len(analysis.BestCategories) == 0 {
		t.Fatal("expected BestCategories to be populated")
	}
	// cs.SE (0.8) and cs.AI (0.5) are both significant
	if analysis.BestCategories[0].Category != "cs.SE" {
		t.Errorf("best category: want cs.SE, got %s", analysis.BestCategories[0].Category)
	}

	// Best language should be go (1.0 ship rate)
	if len(analysis.BestLanguages) == 0 {
		t.Fatal("expected BestLanguages to be populated")
	}
	if analysis.BestLanguages[0].Language != "go" {
		t.Errorf("best language: want go, got %s", analysis.BestLanguages[0].Language)
	}
	if math.Abs(analysis.BestLanguages[0].ShipRate-1.0) > 0.01 {
		t.Errorf("go ship rate: want 1.0, got %.2f", analysis.BestLanguages[0].ShipRate)
	}

	// Optimal complexity should be 1000-3000 (3 samples, 100% rate)
	if analysis.OptimalComplexity.Min != 1000 || analysis.OptimalComplexity.Max != 3000 {
		t.Errorf("optimal complexity: want 1000-3000, got %d-%d", analysis.OptimalComplexity.Min, analysis.OptimalComplexity.Max)
	}

	// RepoCountImpact: high repo (4-10 = 0.8) vs low repo (1-3 best = ?)
	// 1-3: ideas 2(2, failed), 5(1, failed), 6(3, shipped) -> 1/3 = 0.33
	// so impact = 0.8 - 0.33 = 0.47
	if analysis.RepoCountImpact < 0.4 {
		t.Errorf("RepoCountImpact: want >= 0.4, got %.2f", analysis.RepoCountImpact)
	}
}

func TestRecommendIdeaEngineTuning(t *testing.T) {
	ideas, builds := makeTestData()
	correlations := CorrelateIdeasToOutcomes(ideas, builds)
	analysis := buildAnalysis(ideas, builds, correlations)
	recs := RecommendIdeaEngineTuning(analysis)

	if len(recs) == 0 {
		t.Fatal("expected at least one recommendation")
	}

	// Should have category, language, complexity, and research_depth recommendations
	areas := make(map[string]bool)
	for _, r := range recs {
		areas[r.Area] = true
		if r.Action == "" {
			t.Errorf("recommendation for %s has empty action", r.Area)
		}
		if r.Impact == "" {
			t.Errorf("recommendation for %s has empty impact", r.Area)
		}
	}

	for _, expected := range []string{"categories", "languages", "complexity", "research_depth"} {
		if !areas[expected] {
			t.Errorf("missing recommendation for area: %s", expected)
		}
	}
}

func TestRecommendIdeaEngineTuning_HighFailureRate(t *testing.T) {
	analysis := &IdeaAnalysis{
		TotalIdeas:         10,
		DeliveredToFactory: 10,
		BuiltSuccessfully:  2,
		BuildFailureRate:   0.8,
	}

	recs := RecommendIdeaEngineTuning(analysis)
	found := false
	for _, r := range recs {
		if r.Area == "overall" {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected 'overall' recommendation when failure rate > 50%")
	}
}

func TestOverallShipRate(t *testing.T) {
	a := &IdeaAnalysis{
		DeliveredToFactory: 0,
		BuiltSuccessfully:  0,
	}
	if a.overallShipRate() != 0 {
		t.Error("expected 0 ship rate with no deliveries")
	}

	a.DeliveredToFactory = 10
	a.BuiltSuccessfully = 7
	if math.Abs(a.overallShipRate()-0.7) > 0.01 {
		t.Errorf("expected 0.7, got %.2f", a.overallShipRate())
	}
}

// --- test helpers ---

func filterCorrelations(correlations []Correlation, dimension string) []Correlation {
	var filtered []Correlation
	for _, c := range correlations {
		if c.Dimension == dimension {
			filtered = append(filtered, c)
		}
	}
	return filtered
}

func findCorrelation(correlations []Correlation, value string) *Correlation {
	for _, c := range correlations {
		if c.Value == value {
			return &c
		}
	}
	return nil
}
