package collector

import (
	"fmt"
	"time"

	"github.com/timholm/factory-brain/internal/config"
)

// HealthReport is the complete health snapshot of the factory pipeline.
type HealthReport struct {
	Timestamp time.Time `json:"timestamp"`

	// Kubernetes
	Pods []PodStatus `json:"pods"`

	// Postgres stats
	PaperCount     int `json:"paper_count"`
	EmbeddingCount int `json:"embedding_count"`
	CandidateCount int `json:"candidate_count"`
	SpecCount      int `json:"spec_count"`

	// Build pipeline
	BuildsShipped int          `json:"builds_shipped"`
	BuildsFailed  int          `json:"builds_failed"`
	BuildsQueued  int          `json:"builds_queued"`
	RecentErrors  []BuildError `json:"recent_errors"`

	// idea-engine throughput
	SpecsToday    int     `json:"specs_today"`
	SpecsThisWeek int     `json:"specs_this_week"`
	AvgSpecScore  float64 `json:"avg_spec_score"`

	// LLM Router
	RouterRequests    int                `json:"router_requests"`
	RouterCostToday   float64            `json:"router_cost_today"`
	ModelDistribution map[string]int     `json:"model_distribution"`
	RouterBackends    []RouterBackend    `json:"router_backends"`

	// GitHub
	TotalRepos   int            `json:"total_repos"`
	RecentPushes []RecentPush   `json:"recent_pushes"`

	// Archive
	LastSyncTime    time.Time `json:"last_sync_time"`
	PaperGrowthRate float64   `json:"paper_growth_rate"`

	// Errors encountered during collection (non-fatal)
	CollectionErrors []string `json:"collection_errors,omitempty"`
}

// PodStatus represents a Kubernetes pod's status.
type PodStatus struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Restarts int    `json:"restarts"`
	Age      string `json:"age"`
	Ready    string `json:"ready"`
}

// BuildError is a recent failed build with its error log.
type BuildError struct {
	ID        int       `json:"id"`
	RepoName  string    `json:"repo_name"`
	Stage     string    `json:"stage"`
	ErrorLog  string    `json:"error_log"`
	CreatedAt time.Time `json:"created_at"`
}

// RouterBackend is an LLM router backend status.
type RouterBackend struct {
	Name    string `json:"name"`
	Model   string `json:"model"`
	Healthy bool   `json:"healthy"`
}

// RecentPush is a recent GitHub push event.
type RecentPush struct {
	Repo      string    `json:"repo"`
	Branch    string    `json:"branch"`
	PushedAt  time.Time `json:"pushed_at"`
}

// Collector gathers health data from all factory services.
type Collector struct {
	cfg      *config.Config
	k8s      *K8sCollector
	pg       *PostgresCollector
	sqlite   *SQLiteCollector
	gh       *GitHubCollector
	router   *RouterCollector
}

// New creates a new Collector with all sub-collectors initialized.
func New(cfg *config.Config) *Collector {
	return &Collector{
		cfg:    cfg,
		k8s:    NewK8sCollector(cfg.K8sNamespace),
		pg:     NewPostgresCollector(cfg.PostgresURL),
		sqlite: NewSQLiteCollector(cfg.FactoryDataDir),
		gh:     NewGitHubCollector(cfg.GitHubToken, cfg.GitHubUser),
		router: NewRouterCollector(cfg.LLMRouterURL),
	}
}

// Collect gathers the full health report. Partial failures are captured
// in CollectionErrors rather than aborting the entire collection.
func (c *Collector) Collect() (*HealthReport, error) {
	report := &HealthReport{
		Timestamp:         time.Now().UTC(),
		ModelDistribution: make(map[string]int),
	}

	// K8s pods
	pods, err := c.k8s.GetPods()
	if err != nil {
		report.CollectionErrors = append(report.CollectionErrors, fmt.Sprintf("k8s: %v", err))
	} else {
		report.Pods = pods
	}

	// Postgres stats
	pgStats, err := c.pg.GetStats()
	if err != nil {
		report.CollectionErrors = append(report.CollectionErrors, fmt.Sprintf("postgres: %v", err))
	} else {
		report.PaperCount = pgStats.PaperCount
		report.EmbeddingCount = pgStats.EmbeddingCount
		report.CandidateCount = pgStats.CandidateCount
		report.SpecCount = pgStats.SpecCount
		report.LastSyncTime = pgStats.LastSyncTime
		report.PaperGrowthRate = pgStats.PaperGrowthRate
		report.AvgSpecScore = pgStats.AvgSpecScore
		report.SpecsToday = pgStats.SpecsToday
		report.SpecsThisWeek = pgStats.SpecsThisWeek
	}

	// SQLite build stats
	buildStats, err := c.sqlite.GetBuildStats()
	if err != nil {
		report.CollectionErrors = append(report.CollectionErrors, fmt.Sprintf("sqlite: %v", err))
	} else {
		report.BuildsShipped = buildStats.Shipped
		report.BuildsFailed = buildStats.Failed
		report.BuildsQueued = buildStats.Queued
		report.RecentErrors = buildStats.RecentErrors
	}

	// GitHub stats
	ghStats, err := c.gh.GetStats()
	if err != nil {
		report.CollectionErrors = append(report.CollectionErrors, fmt.Sprintf("github: %v", err))
	} else {
		report.TotalRepos = ghStats.TotalRepos
		report.RecentPushes = ghStats.RecentPushes
	}

	// Router stats
	routerStats, err := c.router.GetStats()
	if err != nil {
		report.CollectionErrors = append(report.CollectionErrors, fmt.Sprintf("router: %v", err))
	} else {
		report.RouterRequests = routerStats.TotalRequests
		report.RouterCostToday = routerStats.CostToday
		report.ModelDistribution = routerStats.ModelDistribution
		report.RouterBackends = routerStats.Backends
	}

	return report, nil
}

// FormatForLLM produces a human-readable text summary of the health report
// suitable for sending to an LLM for analysis.
func (r *HealthReport) FormatForLLM() string {
	s := fmt.Sprintf("=== Factory Health Report ===\nTimestamp: %s\n\n", r.Timestamp.Format(time.RFC3339))

	// Pods
	s += "--- Kubernetes Pods ---\n"
	if len(r.Pods) == 0 {
		s += "(no pod data)\n"
	}
	for _, p := range r.Pods {
		s += fmt.Sprintf("  %-40s  Status=%-12s Ready=%-6s Restarts=%d  Age=%s\n",
			p.Name, p.Status, p.Ready, p.Restarts, p.Age)
	}

	// Database
	s += fmt.Sprintf("\n--- Database ---\n")
	s += fmt.Sprintf("  Papers: %d  Embeddings: %d  Candidates: %d  Specs: %d\n",
		r.PaperCount, r.EmbeddingCount, r.CandidateCount, r.SpecCount)
	s += fmt.Sprintf("  Last archive sync: %s  Paper growth rate: %.1f/day\n",
		r.LastSyncTime.Format(time.RFC3339), r.PaperGrowthRate)

	// Build pipeline
	s += fmt.Sprintf("\n--- Build Pipeline ---\n")
	s += fmt.Sprintf("  Shipped: %d  Failed: %d  Queued: %d\n",
		r.BuildsShipped, r.BuildsFailed, r.BuildsQueued)
	if len(r.RecentErrors) > 0 {
		s += "  Recent errors:\n"
		for _, e := range r.RecentErrors {
			log := e.ErrorLog
			if len(log) > 500 {
				log = log[:500] + "..."
			}
			s += fmt.Sprintf("    [%d] %s stage=%s at=%s\n      %s\n",
				e.ID, e.RepoName, e.Stage, e.CreatedAt.Format(time.RFC3339), log)
		}
	}

	// idea-engine
	s += fmt.Sprintf("\n--- Idea Engine ---\n")
	s += fmt.Sprintf("  Specs today: %d  This week: %d  Avg score: %.2f\n",
		r.SpecsToday, r.SpecsThisWeek, r.AvgSpecScore)

	// Router
	s += fmt.Sprintf("\n--- LLM Router ---\n")
	s += fmt.Sprintf("  Total requests: %d  Cost today: $%.4f\n", r.RouterRequests, r.RouterCostToday)
	if len(r.ModelDistribution) > 0 {
		s += "  Model distribution:\n"
		for model, count := range r.ModelDistribution {
			s += fmt.Sprintf("    %s: %d\n", model, count)
		}
	}
	if len(r.RouterBackends) > 0 {
		s += "  Backends:\n"
		for _, b := range r.RouterBackends {
			healthy := "UP"
			if !b.Healthy {
				healthy = "DOWN"
			}
			s += fmt.Sprintf("    %s (%s) — %s\n", b.Name, b.Model, healthy)
		}
	}

	// GitHub
	s += fmt.Sprintf("\n--- GitHub ---\n")
	s += fmt.Sprintf("  Total repos: %d\n", r.TotalRepos)
	if len(r.RecentPushes) > 0 {
		s += "  Recent pushes:\n"
		for _, p := range r.RecentPushes {
			s += fmt.Sprintf("    %s (%s) at %s\n", p.Repo, p.Branch, p.PushedAt.Format(time.RFC3339))
		}
	}

	// Collection errors
	if len(r.CollectionErrors) > 0 {
		s += "\n--- Collection Errors ---\n"
		for _, e := range r.CollectionErrors {
			s += fmt.Sprintf("  ! %s\n", e)
		}
	}

	return s
}
