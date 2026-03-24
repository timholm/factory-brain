package analyzer

import (
	"database/sql"
	"fmt"
	"math"
	"sort"
	"time"

	_ "github.com/lib/pq"
	_ "github.com/mattn/go-sqlite3"
)

// Idea represents a candidate from idea-engine's Postgres candidates table.
type Idea struct {
	ID             int
	Title          string
	Category       string // arXiv primary category (e.g. cs.SE, cs.AI)
	Language       string // target implementation language
	EstimatedLines int
	RepoCount      int     // number of GitHub repos found during research
	Score          float64 // idea-engine's internal score
	CreatedAt      time.Time
}

// Build represents a build outcome from the factory's SQLite build_queue.
type Build struct {
	ID         int
	IdeaID     int // FK back to idea/candidate
	RepoName   string
	Status     string // "shipped", "failed", "building", "queued"
	Stage      string // last stage reached: "clone", "build", "test", "deploy"
	ErrorLog   string
	StartedAt  time.Time
	FinishedAt time.Time
}

// IdeaAnalysis is the full analysis result correlating ideas to build outcomes.
type IdeaAnalysis struct {
	TotalIdeas         int            `json:"total_ideas"`
	DeliveredToFactory int            `json:"delivered_to_factory"`
	BuiltSuccessfully  int            `json:"built_successfully"`
	BuildFailureRate   float64        `json:"build_failure_rate"`
	BestCategories     []CategoryStat `json:"best_categories"`
	BestLanguages      []LanguageStat `json:"best_languages"`
	OptimalComplexity  Range          `json:"optimal_complexity"`
	RepoCountImpact    float64        `json:"repo_count_impact"`
	Recommendations    []Recommendation `json:"recommendations"`
	GeneratedAt        time.Time      `json:"generated_at"`
}

// CategoryStat tracks build success rate for an arXiv category.
type CategoryStat struct {
	Category    string  `json:"category"`
	TotalBuilds int     `json:"total_builds"`
	Shipped     int     `json:"shipped"`
	ShipRate    float64 `json:"ship_rate"`
}

// LanguageStat tracks build success rate for a target language.
type LanguageStat struct {
	Language    string  `json:"language"`
	TotalBuilds int     `json:"total_builds"`
	Shipped     int     `json:"shipped"`
	ShipRate    float64 `json:"ship_rate"`
}

// Range represents a numeric range.
type Range struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// Correlation links an idea characteristic to build outcome probability.
type Correlation struct {
	Dimension   string  `json:"dimension"`   // e.g. "category", "language", "estimated_lines", "repo_count"
	Value       string  `json:"value"`       // e.g. "cs.SE", "go", "3000-5000"
	SampleSize  int     `json:"sample_size"`
	SuccessRate float64 `json:"success_rate"`
	Significant bool    `json:"significant"` // true if sample_size >= minSampleSize
}

// Recommendation is a tuning suggestion for idea-engine.
type Recommendation struct {
	Area   string `json:"area"`   // "categories", "languages", "complexity", "research_depth"
	Action string `json:"action"` // e.g. "increase cs.SE focus", "avoid rust", "target 3000-5000 lines"
	Impact string `json:"impact"` // e.g. "expected +15% ship rate"
}

const minSampleSize = 3

// AnalyzeIdeaQuality reads ideas from Postgres and build outcomes from SQLite,
// correlates them, and returns a full analysis with recommendations.
func AnalyzeIdeaQuality(postgresURL string, sqliteDB string) (*IdeaAnalysis, error) {
	ideas, err := loadIdeas(postgresURL)
	if err != nil {
		return nil, fmt.Errorf("loading ideas from postgres: %w", err)
	}

	builds, err := loadBuilds(sqliteDB)
	if err != nil {
		return nil, fmt.Errorf("loading builds from sqlite: %w", err)
	}

	correlations := CorrelateIdeasToOutcomes(ideas, builds)

	analysis := buildAnalysis(ideas, builds, correlations)
	analysis.Recommendations = RecommendIdeaEngineTuning(analysis)

	return analysis, nil
}

// loadIdeas reads all candidates from Postgres.
func loadIdeas(postgresURL string) ([]Idea, error) {
	db, err := sql.Open("postgres", postgresURL)
	if err != nil {
		return nil, fmt.Errorf("connecting to postgres: %w", err)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("pinging postgres: %w", err)
	}

	rows, err := db.Query(`
		SELECT id, title,
			COALESCE(primary_category, ''),
			COALESCE(target_language, ''),
			COALESCE(estimated_lines, 0),
			COALESCE(repo_count, 0),
			COALESCE(score, 0),
			created_at
		FROM candidates
		ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("querying candidates: %w", err)
	}
	defer rows.Close()

	var ideas []Idea
	for rows.Next() {
		var idea Idea
		if err := rows.Scan(
			&idea.ID, &idea.Title, &idea.Category, &idea.Language,
			&idea.EstimatedLines, &idea.RepoCount, &idea.Score, &idea.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scanning candidate row: %w", err)
		}
		ideas = append(ideas, idea)
	}
	return ideas, rows.Err()
}

// loadBuilds reads build outcomes from the factory's SQLite build_queue.
func loadBuilds(sqliteDB string) ([]Build, error) {
	db, err := sql.Open("sqlite3", sqliteDB)
	if err != nil {
		return nil, fmt.Errorf("opening sqlite: %w", err)
	}
	defer db.Close()

	rows, err := db.Query(`
		SELECT id,
			COALESCE(idea_id, 0),
			COALESCE(repo_name, ''),
			COALESCE(status, ''),
			COALESCE(stage, ''),
			COALESCE(error_log, ''),
			COALESCE(started_at, ''),
			COALESCE(finished_at, '')
		FROM build_queue
		ORDER BY id DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("querying build_queue: %w", err)
	}
	defer rows.Close()

	var builds []Build
	for rows.Next() {
		var b Build
		var startedStr, finishedStr string
		if err := rows.Scan(
			&b.ID, &b.IdeaID, &b.RepoName, &b.Status,
			&b.Stage, &b.ErrorLog, &startedStr, &finishedStr,
		); err != nil {
			return nil, fmt.Errorf("scanning build row: %w", err)
		}
		if startedStr != "" {
			b.StartedAt, _ = time.Parse(time.RFC3339, startedStr)
		}
		if finishedStr != "" {
			b.FinishedAt, _ = time.Parse(time.RFC3339, finishedStr)
		}
		builds = append(builds, b)
	}
	return builds, rows.Err()
}

// CorrelateIdeasToOutcomes maps idea characteristics to build success rates.
func CorrelateIdeasToOutcomes(ideas []Idea, builds []Build) []Correlation {
	// Build lookup: idea_id -> build
	buildByIdea := make(map[int]Build)
	for _, b := range builds {
		if b.IdeaID > 0 {
			buildByIdea[b.IdeaID] = b
		}
	}

	// Only keep ideas that have a corresponding build
	type matched struct {
		idea  Idea
		build Build
	}
	var pairs []matched
	for _, idea := range ideas {
		if b, ok := buildByIdea[idea.ID]; ok {
			pairs = append(pairs, matched{idea: idea, build: b})
		}
	}

	var correlations []Correlation

	// --- Category correlations ---
	catStats := make(map[string]*struct{ total, shipped int })
	for _, p := range pairs {
		cat := p.idea.Category
		if cat == "" {
			cat = "unknown"
		}
		s, ok := catStats[cat]
		if !ok {
			s = &struct{ total, shipped int }{}
			catStats[cat] = s
		}
		s.total++
		if p.build.Status == "shipped" {
			s.shipped++
		}
	}
	for cat, s := range catStats {
		rate := 0.0
		if s.total > 0 {
			rate = float64(s.shipped) / float64(s.total)
		}
		correlations = append(correlations, Correlation{
			Dimension:   "category",
			Value:       cat,
			SampleSize:  s.total,
			SuccessRate: rate,
			Significant: s.total >= minSampleSize,
		})
	}

	// --- Language correlations ---
	langStats := make(map[string]*struct{ total, shipped int })
	for _, p := range pairs {
		lang := p.idea.Language
		if lang == "" {
			lang = "unknown"
		}
		s, ok := langStats[lang]
		if !ok {
			s = &struct{ total, shipped int }{}
			langStats[lang] = s
		}
		s.total++
		if p.build.Status == "shipped" {
			s.shipped++
		}
	}
	for lang, s := range langStats {
		rate := 0.0
		if s.total > 0 {
			rate = float64(s.shipped) / float64(s.total)
		}
		correlations = append(correlations, Correlation{
			Dimension:   "language",
			Value:       lang,
			SampleSize:  s.total,
			SuccessRate: rate,
			Significant: s.total >= minSampleSize,
		})
	}

	// --- Complexity (estimated_lines) bucket correlations ---
	type bucket struct {
		label         string
		min, max      int
		total, shipped int
	}
	buckets := []*bucket{
		{label: "0-1000", min: 0, max: 1000},
		{label: "1000-3000", min: 1000, max: 3000},
		{label: "3000-5000", min: 3000, max: 5000},
		{label: "5000-10000", min: 5000, max: 10000},
		{label: "10000+", min: 10000, max: math.MaxInt32},
	}
	for _, p := range pairs {
		lines := p.idea.EstimatedLines
		for _, bk := range buckets {
			if lines >= bk.min && lines < bk.max {
				bk.total++
				if p.build.Status == "shipped" {
					bk.shipped++
				}
				break
			}
		}
	}
	for _, bk := range buckets {
		rate := 0.0
		if bk.total > 0 {
			rate = float64(bk.shipped) / float64(bk.total)
		}
		correlations = append(correlations, Correlation{
			Dimension:   "estimated_lines",
			Value:       bk.label,
			SampleSize:  bk.total,
			SuccessRate: rate,
			Significant: bk.total >= minSampleSize,
		})
	}

	// --- Repo count bucket correlations ---
	type repoBucket struct {
		label          string
		min, max       int
		total, shipped int
	}
	repoBuckets := []*repoBucket{
		{label: "0", min: 0, max: 1},
		{label: "1-3", min: 1, max: 4},
		{label: "4-10", min: 4, max: 11},
		{label: "10+", min: 11, max: math.MaxInt32},
	}
	for _, p := range pairs {
		rc := p.idea.RepoCount
		for _, rb := range repoBuckets {
			if rc >= rb.min && rc < rb.max {
				rb.total++
				if p.build.Status == "shipped" {
					rb.shipped++
				}
				break
			}
		}
	}
	for _, rb := range repoBuckets {
		rate := 0.0
		if rb.total > 0 {
			rate = float64(rb.shipped) / float64(rb.total)
		}
		correlations = append(correlations, Correlation{
			Dimension:   "repo_count",
			Value:       rb.label,
			SampleSize:  rb.total,
			SuccessRate: rate,
			Significant: rb.total >= minSampleSize,
		})
	}

	return correlations
}

// buildAnalysis assembles the IdeaAnalysis from raw data and correlations.
func buildAnalysis(ideas []Idea, builds []Build, correlations []Correlation) *IdeaAnalysis {
	a := &IdeaAnalysis{
		TotalIdeas:  len(ideas),
		GeneratedAt: time.Now().UTC(),
	}

	// Count ideas that were delivered to factory (have a build)
	ideaIDs := make(map[int]bool)
	for _, b := range builds {
		if b.IdeaID > 0 {
			ideaIDs[b.IdeaID] = true
		}
	}
	a.DeliveredToFactory = len(ideaIDs)

	// Count successful builds
	for _, b := range builds {
		if b.Status == "shipped" {
			a.BuiltSuccessfully++
		}
	}

	// Failure rate
	completed := 0
	failed := 0
	for _, b := range builds {
		if b.Status == "shipped" || b.Status == "failed" {
			completed++
			if b.Status == "failed" {
				failed++
			}
		}
	}
	if completed > 0 {
		a.BuildFailureRate = float64(failed) / float64(completed)
	}

	// Best categories (sorted by ship rate, significant only)
	var cats []CategoryStat
	for _, c := range correlations {
		if c.Dimension == "category" && c.Significant {
			cats = append(cats, CategoryStat{
				Category:    c.Value,
				TotalBuilds: c.SampleSize,
				Shipped:     int(math.Round(c.SuccessRate * float64(c.SampleSize))),
				ShipRate:    c.SuccessRate,
			})
		}
	}
	sort.Slice(cats, func(i, j int) bool { return cats[i].ShipRate > cats[j].ShipRate })
	a.BestCategories = cats

	// Best languages (sorted by ship rate, significant only)
	var langs []LanguageStat
	for _, c := range correlations {
		if c.Dimension == "language" && c.Significant {
			langs = append(langs, LanguageStat{
				Language:    c.Value,
				TotalBuilds: c.SampleSize,
				Shipped:     int(math.Round(c.SuccessRate * float64(c.SampleSize))),
				ShipRate:    c.SuccessRate,
			})
		}
	}
	sort.Slice(langs, func(i, j int) bool { return langs[i].ShipRate > langs[j].ShipRate })
	a.BestLanguages = langs

	// Optimal complexity: find the estimated_lines bucket with the best ship rate
	bestLinesRate := 0.0
	for _, c := range correlations {
		if c.Dimension == "estimated_lines" && c.Significant && c.SuccessRate > bestLinesRate {
			bestLinesRate = c.SuccessRate
			switch c.Value {
			case "0-1000":
				a.OptimalComplexity = Range{Min: 0, Max: 1000}
			case "1000-3000":
				a.OptimalComplexity = Range{Min: 1000, Max: 3000}
			case "3000-5000":
				a.OptimalComplexity = Range{Min: 3000, Max: 5000}
			case "5000-10000":
				a.OptimalComplexity = Range{Min: 5000, Max: 10000}
			case "10000+":
				a.OptimalComplexity = Range{Min: 10000, Max: 50000}
			}
		}
	}

	// Repo count impact: compare high repo count success to low repo count success
	lowRepoRate := 0.0
	highRepoRate := 0.0
	for _, c := range correlations {
		if c.Dimension == "repo_count" && c.Significant {
			switch c.Value {
			case "0", "1-3":
				if c.SuccessRate > lowRepoRate {
					lowRepoRate = c.SuccessRate
				}
			case "4-10", "10+":
				if c.SuccessRate > highRepoRate {
					highRepoRate = c.SuccessRate
				}
			}
		}
	}
	a.RepoCountImpact = highRepoRate - lowRepoRate

	return a
}

// RecommendIdeaEngineTuning generates actionable recommendations from the analysis.
func RecommendIdeaEngineTuning(analysis *IdeaAnalysis) []Recommendation {
	var recs []Recommendation

	// Overall failure rate recommendation
	if analysis.BuildFailureRate > 0.5 {
		recs = append(recs, Recommendation{
			Area:   "overall",
			Action: fmt.Sprintf("build failure rate is %.0f%% -- tighten idea-engine scoring thresholds", analysis.BuildFailureRate*100),
			Impact: "expected reduction in wasted build cycles",
		})
	}

	// Category recommendations
	if len(analysis.BestCategories) > 0 {
		best := analysis.BestCategories[0]
		if best.ShipRate > 0 {
			recs = append(recs, Recommendation{
				Area:   "categories",
				Action: fmt.Sprintf("increase %s focus (%.0f%% ship rate, n=%d)", best.Category, best.ShipRate*100, best.TotalBuilds),
				Impact: fmt.Sprintf("expected +%.0f%% ship rate by weighting this category", (best.ShipRate-analysis.overallShipRate())*100),
			})
		}

		// Find worst category to avoid
		worst := analysis.BestCategories[len(analysis.BestCategories)-1]
		if worst.ShipRate < analysis.overallShipRate() && worst.Category != best.Category {
			recs = append(recs, Recommendation{
				Area:   "categories",
				Action: fmt.Sprintf("reduce %s weight (%.0f%% ship rate vs %.0f%% overall)", worst.Category, worst.ShipRate*100, analysis.overallShipRate()*100),
				Impact: "expected reduction in failed builds",
			})
		}
	}

	// Language recommendations
	if len(analysis.BestLanguages) > 0 {
		best := analysis.BestLanguages[0]
		if best.ShipRate > 0 {
			recs = append(recs, Recommendation{
				Area:   "languages",
				Action: fmt.Sprintf("prefer %s targets (%.0f%% ship rate)", best.Language, best.ShipRate*100),
				Impact: fmt.Sprintf("expected +%.0f%% ship rate", (best.ShipRate-analysis.overallShipRate())*100),
			})
		}

		worst := analysis.BestLanguages[len(analysis.BestLanguages)-1]
		if worst.ShipRate < analysis.overallShipRate() && worst.Language != best.Language {
			recs = append(recs, Recommendation{
				Area:   "languages",
				Action: fmt.Sprintf("avoid %s targets (%.0f%% ship rate)", worst.Language, worst.ShipRate*100),
				Impact: "expected reduction in failed builds",
			})
		}
	}

	// Complexity recommendation
	if analysis.OptimalComplexity.Max > 0 {
		recs = append(recs, Recommendation{
			Area:   "complexity",
			Action: fmt.Sprintf("target %d-%d estimated lines", analysis.OptimalComplexity.Min, analysis.OptimalComplexity.Max),
			Impact: "this complexity range has the highest ship rate",
		})
	}

	// Research depth recommendation
	if analysis.RepoCountImpact > 0.1 {
		recs = append(recs, Recommendation{
			Area:   "research_depth",
			Action: "prefer ideas with 4+ existing GitHub repos in research",
			Impact: fmt.Sprintf("more repos correlates with +%.0f%% ship rate", analysis.RepoCountImpact*100),
		})
	} else if analysis.RepoCountImpact < -0.1 {
		recs = append(recs, Recommendation{
			Area:   "research_depth",
			Action: "repo count does not predict success -- deprioritize as a scoring factor",
			Impact: "high repo count ideas do not ship better",
		})
	}

	return recs
}

// overallShipRate returns the overall ship rate across all builds.
func (a *IdeaAnalysis) overallShipRate() float64 {
	if a.DeliveredToFactory == 0 {
		return 0
	}
	return float64(a.BuiltSuccessfully) / float64(a.DeliveredToFactory)
}
