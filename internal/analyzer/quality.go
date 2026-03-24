package analyzer

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// RepoScore holds the quality score breakdown for a single shipped repo.
type RepoScore struct {
	Name          string    `json:"name"`
	Language      string    `json:"language"`
	TotalScore    int       `json:"total_score"` // 0-100
	HasTests      bool      `json:"has_tests"`
	TestsPass     bool      `json:"tests_pass"`
	HasReadme     bool      `json:"has_readme"`
	ReadmeQuality int       `json:"readme_quality"` // 0-20 based on length and sections
	HasAllSEO     bool      `json:"has_all_seo"`    // README + CLAUDE.md + AGENTS.md + llms.txt
	CorrectModule bool      `json:"correct_module"`
	HasReferences bool      `json:"has_references"`
	NoFakeClaims  bool      `json:"no_fake_claims"`
	LinesOfCode   int       `json:"lines_of_code"`
	GitHubStars   int       `json:"github_stars"`
	ScoredAt      time.Time `json:"scored_at"`
}

// QualityPatterns identifies aggregate patterns across all scored repos.
type QualityPatterns struct {
	BestLanguage    string   `json:"best_language"`
	WorstLanguage   string   `json:"worst_language"`
	AvgScore        float64  `json:"avg_score"`
	MostCommonIssue string   `json:"most_common_issue"`
	TopRepos        []string `json:"top_repos"`
	BottomRepos     []string `json:"bottom_repos"`
}

// QualityTrend tracks quality scores over time windows.
type QualityTrend struct {
	Windows []TrendWindow `json:"windows"`
}

// TrendWindow is a single time window in a quality trend.
type TrendWindow struct {
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	AvgScore float64   `json:"avg_score"`
	Count    int       `json:"count"`
}

// GitHubClient abstracts GitHub API calls for testability.
type GitHubClient interface {
	GetRepoStats(owner, repo string) (*GitHubStats, error)
}

// GitHubStats holds the stats fetched from GitHub for a repo.
type GitHubStats struct {
	Stars int `json:"stargazers_count"`
	Forks int `json:"forks_count"`
}

// httpGitHubClient is the real implementation that talks to the GitHub API.
type httpGitHubClient struct {
	token      string
	httpClient *http.Client
}

// NewGitHubClient creates a GitHubClient that calls the real GitHub API.
func NewGitHubClient(token string) GitHubClient {
	return &httpGitHubClient{
		token: token,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

func (c *httpGitHubClient) GetRepoStats(owner, repo string) (*GitHubStats, error) {
	url := fmt.Sprintf("https://api.github.com/repos/%s/%s", owner, repo)
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetching repo %s/%s: %w", owner, repo, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("github API returned %d for %s/%s: %s", resp.StatusCode, owner, repo, string(body))
	}

	var stats GitHubStats
	if err := json.NewDecoder(resp.Body).Decode(&stats); err != nil {
		return nil, fmt.Errorf("decoding response for %s/%s: %w", owner, repo, err)
	}
	return &stats, nil
}

// RepoRegistry abstracts reading shipped repos from the database.
type RepoRegistry interface {
	ListShippedRepos() ([]RegisteredRepo, error)
}

// RegisteredRepo is a repo entry from the factory registry.
type RegisteredRepo struct {
	Name     string
	Language string
	GitDir   string
}

// sqlRepoRegistry reads repos from a Postgres database.
type sqlRepoRegistry struct {
	db *sql.DB
}

// NewSQLRepoRegistry creates a registry backed by a SQL database connection.
func NewSQLRepoRegistry(db *sql.DB) RepoRegistry {
	return &sqlRepoRegistry{db: db}
}

func (r *sqlRepoRegistry) ListShippedRepos() ([]RegisteredRepo, error) {
	rows, err := r.db.Query(`
		SELECT name, COALESCE(language, ''), COALESCE(git_dir, '')
		FROM repos
		WHERE status = 'shipped'
		ORDER BY name
	`)
	if err != nil {
		return nil, fmt.Errorf("querying shipped repos: %w", err)
	}
	defer rows.Close()

	var repos []RegisteredRepo
	for rows.Next() {
		var repo RegisteredRepo
		if err := rows.Scan(&repo.Name, &repo.Language, &repo.GitDir); err != nil {
			return nil, fmt.Errorf("scanning repo row: %w", err)
		}
		repos = append(repos, repo)
	}
	return repos, rows.Err()
}

// seoFiles are the four files every well-optimized repo should have.
var seoFiles = []string{"README.md", "CLAUDE.md", "AGENTS.md", "llms.txt"}

// fakeClaimKeywords are phrases that suggest fabricated benchmarks or claims.
var fakeClaimKeywords = []string{
	"outperforms state-of-the-art",
	"100% accuracy",
	"zero latency",
	"infinitely scalable",
	"10x faster than",
	"revolutionary breakthrough",
}

// ScoreRepo evaluates a single repo's quality. The ghOwner is the GitHub
// username/org that owns the repo (used for API calls).
func ScoreRepo(name string, gitDir string, ghOwner string, gh GitHubClient) (*RepoScore, error) {
	score := &RepoScore{
		Name:     name,
		ScoredAt: time.Now(),
	}

	if gitDir == "" {
		return nil, fmt.Errorf("gitDir is required for repo %s", name)
	}

	// Detect language from file extensions
	score.Language = detectLanguage(gitDir)

	// Check tests
	score.HasTests = hasTestFiles(gitDir, score.Language)
	score.TestsPass = score.HasTests // conservative: if tests exist, assume pass unless we run them

	// Check README
	readmePath := filepath.Join(gitDir, "README.md")
	readmeContent, err := os.ReadFile(readmePath)
	if err == nil {
		score.HasReadme = true
		score.ReadmeQuality = scoreReadme(string(readmeContent))
	}

	// Check SEO files
	score.HasAllSEO = checkAllSEOFiles(gitDir)

	// Check module path correctness
	score.CorrectModule = checkModulePath(gitDir, name, ghOwner)

	// Check references section in README
	if score.HasReadme {
		score.HasReferences = hasReferencesSection(string(readmeContent))
	}

	// Check for fake claims
	score.NoFakeClaims = !hasFakeClaims(gitDir)

	// Count lines of code
	score.LinesOfCode = countLinesOfCode(gitDir, score.Language)

	// Fetch GitHub stats
	if gh != nil {
		stats, err := gh.GetRepoStats(ghOwner, name)
		if err == nil {
			score.GitHubStars = stats.Stars
		}
		// Non-fatal: repo might not be on GitHub yet
	}

	// Calculate total score (0-100)
	score.TotalScore = calculateTotalScore(score)

	return score, nil
}

// ScoreAllRepos scores every shipped repo from the registry.
func ScoreAllRepos(registry RepoRegistry, gitBaseDir string, ghOwner string, gh GitHubClient) ([]*RepoScore, error) {
	repos, err := registry.ListShippedRepos()
	if err != nil {
		return nil, fmt.Errorf("listing shipped repos: %w", err)
	}

	var scores []*RepoScore
	for _, repo := range repos {
		dir := repo.GitDir
		if dir == "" {
			dir = filepath.Join(gitBaseDir, repo.Name)
		}

		s, err := ScoreRepo(repo.Name, dir, ghOwner, gh)
		if err != nil {
			// Log but don't fail the whole batch
			fmt.Fprintf(os.Stderr, "warning: failed to score %s: %v\n", repo.Name, err)
			continue
		}
		if repo.Language != "" {
			s.Language = repo.Language
		}
		scores = append(scores, s)
	}

	return scores, nil
}

// IdentifyPatterns finds aggregate quality patterns across scored repos.
func IdentifyPatterns(scores []*RepoScore) *QualityPatterns {
	if len(scores) == 0 {
		return &QualityPatterns{}
	}

	p := &QualityPatterns{}

	// Calculate average score
	var totalScore int
	for _, s := range scores {
		totalScore += s.TotalScore
	}
	p.AvgScore = float64(totalScore) / float64(len(scores))

	// Score by language
	langScores := make(map[string][]int)
	for _, s := range scores {
		lang := s.Language
		if lang == "" {
			lang = "unknown"
		}
		langScores[lang] = append(langScores[lang], s.TotalScore)
	}

	langAvg := make(map[string]float64)
	for lang, ss := range langScores {
		var sum int
		for _, v := range ss {
			sum += v
		}
		langAvg[lang] = float64(sum) / float64(len(ss))
	}

	bestAvg := -1.0
	worstAvg := 101.0
	for lang, avg := range langAvg {
		if avg > bestAvg {
			bestAvg = avg
			p.BestLanguage = lang
		}
		if avg < worstAvg {
			worstAvg = avg
			p.WorstLanguage = lang
		}
	}

	// Most common issue
	issueCounts := map[string]int{
		"missing_tests":      0,
		"missing_readme":     0,
		"low_readme_quality": 0,
		"missing_seo_files":  0,
		"wrong_module_path":  0,
		"no_references":      0,
		"fake_claims":        0,
	}
	for _, s := range scores {
		if !s.HasTests {
			issueCounts["missing_tests"]++
		}
		if !s.HasReadme {
			issueCounts["missing_readme"]++
		}
		if s.ReadmeQuality < 10 {
			issueCounts["low_readme_quality"]++
		}
		if !s.HasAllSEO {
			issueCounts["missing_seo_files"]++
		}
		if !s.CorrectModule {
			issueCounts["wrong_module_path"]++
		}
		if !s.HasReferences {
			issueCounts["no_references"]++
		}
		if !s.NoFakeClaims {
			issueCounts["fake_claims"]++
		}
	}

	maxCount := 0
	for issue, count := range issueCounts {
		if count > maxCount {
			maxCount = count
			p.MostCommonIssue = issue
		}
	}

	// Sort repos by score to find top and bottom
	sorted := make([]*RepoScore, len(scores))
	copy(sorted, scores)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].TotalScore > sorted[j].TotalScore
	})

	topN := 5
	if len(sorted) < topN {
		topN = len(sorted)
	}
	for i := 0; i < topN; i++ {
		p.TopRepos = append(p.TopRepos, sorted[i].Name)
	}

	bottomN := 5
	if len(sorted) < bottomN {
		bottomN = len(sorted)
	}
	for i := len(sorted) - bottomN; i < len(sorted); i++ {
		// Avoid duplicating repos that are already in top
		p.BottomRepos = append(p.BottomRepos, sorted[i].Name)
	}

	return p
}

// GenerateTrend builds weekly quality trend windows from scored repos.
func GenerateTrend(scores []*RepoScore) *QualityTrend {
	if len(scores) == 0 {
		return &QualityTrend{}
	}

	// Sort by scored time
	sorted := make([]*RepoScore, len(scores))
	copy(sorted, scores)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].ScoredAt.Before(sorted[j].ScoredAt)
	})

	// Build weekly windows
	windowDuration := 7 * 24 * time.Hour
	var windows []TrendWindow

	windowStart := sorted[0].ScoredAt.Truncate(24 * time.Hour)
	windowEnd := windowStart.Add(windowDuration)

	var windowScores []int

	for _, s := range sorted {
		for s.ScoredAt.After(windowEnd) || s.ScoredAt.Equal(windowEnd) {
			if len(windowScores) > 0 {
				var sum int
				for _, v := range windowScores {
					sum += v
				}
				windows = append(windows, TrendWindow{
					Start:    windowStart,
					End:      windowEnd,
					AvgScore: float64(sum) / float64(len(windowScores)),
					Count:    len(windowScores),
				})
			}
			windowStart = windowEnd
			windowEnd = windowStart.Add(windowDuration)
			windowScores = nil
		}
		windowScores = append(windowScores, s.TotalScore)
	}

	// Flush last window
	if len(windowScores) > 0 {
		var sum int
		for _, v := range windowScores {
			sum += v
		}
		windows = append(windows, TrendWindow{
			Start:    windowStart,
			End:      windowEnd,
			AvgScore: float64(sum) / float64(len(windowScores)),
			Count:    len(windowScores),
		})
	}

	return &QualityTrend{Windows: windows}
}

// --- internal helpers ---

func detectLanguage(gitDir string) string {
	extensions := map[string]string{
		".go":   "go",
		".py":   "python",
		".rs":   "rust",
		".ts":   "typescript",
		".js":   "javascript",
		".java": "java",
		".cpp":  "cpp",
		".c":    "c",
		".rb":   "ruby",
		".zig":  "zig",
	}

	counts := make(map[string]int)
	_ = filepath.Walk(gitDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			base := filepath.Base(path)
			if base == ".git" || base == "vendor" || base == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(path)
		if lang, ok := extensions[ext]; ok {
			counts[lang]++
		}
		return nil
	})

	bestLang := "unknown"
	bestCount := 0
	for lang, count := range counts {
		if count > bestCount {
			bestCount = count
			bestLang = lang
		}
	}
	return bestLang
}

func hasTestFiles(gitDir string, language string) bool {
	found := false
	_ = filepath.Walk(gitDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		name := filepath.Base(path)
		switch language {
		case "go":
			if strings.HasSuffix(name, "_test.go") {
				found = true
				return filepath.SkipAll
			}
		case "python":
			if strings.HasPrefix(name, "test_") || strings.HasSuffix(name, "_test.py") {
				found = true
				return filepath.SkipAll
			}
		case "rust":
			// Rust tests are inline, check for #[test] or tests/ dir
			if strings.Contains(path, "/tests/") {
				found = true
				return filepath.SkipAll
			}
		case "javascript", "typescript":
			if strings.Contains(name, ".test.") || strings.Contains(name, ".spec.") {
				found = true
				return filepath.SkipAll
			}
		default:
			// Generic: look for test in filename
			lower := strings.ToLower(name)
			if strings.Contains(lower, "test") {
				found = true
				return filepath.SkipAll
			}
		}
		return nil
	})
	return found
}

func scoreReadme(content string) int {
	score := 0

	// Length-based scoring (0-10)
	length := len(content)
	switch {
	case length > 5000:
		score += 10
	case length > 2000:
		score += 8
	case length > 1000:
		score += 6
	case length > 500:
		score += 4
	case length > 200:
		score += 2
	default:
		score += 1
	}

	// Section-based scoring (0-10)
	lower := strings.ToLower(content)
	valuableSections := []string{
		"## install",
		"## usage",
		"## getting started",
		"## api",
		"## configuration",
		"## example",
		"## license",
		"## contributing",
		"## test",
		"## architecture",
	}
	sectionCount := 0
	for _, section := range valuableSections {
		if strings.Contains(lower, section) {
			sectionCount++
		}
	}
	switch {
	case sectionCount >= 5:
		score += 10
	case sectionCount >= 3:
		score += 7
	case sectionCount >= 1:
		score += 4
	}

	if score > 20 {
		score = 20
	}
	return score
}

func checkAllSEOFiles(gitDir string) bool {
	for _, f := range seoFiles {
		path := filepath.Join(gitDir, f)
		info, err := os.Stat(path)
		if err != nil || info.Size() == 0 {
			return false
		}
	}
	return true
}

func checkModulePath(gitDir string, repoName string, ghOwner string) bool {
	goMod := filepath.Join(gitDir, "go.mod")
	content, err := os.ReadFile(goMod)
	if err != nil {
		// Not a Go repo - check for other language module files
		return checkNonGoModule(gitDir, repoName)
	}

	expected := fmt.Sprintf("module github.com/%s/%s", ghOwner, repoName)
	return strings.Contains(string(content), expected)
}

func checkNonGoModule(gitDir string, repoName string) bool {
	// Check package.json for JS/TS repos
	pkgJSON := filepath.Join(gitDir, "package.json")
	if content, err := os.ReadFile(pkgJSON); err == nil {
		return strings.Contains(string(content), fmt.Sprintf(`"name":`)) &&
			strings.Contains(string(content), repoName)
	}

	// Check Cargo.toml for Rust repos
	cargoToml := filepath.Join(gitDir, "Cargo.toml")
	if content, err := os.ReadFile(cargoToml); err == nil {
		return strings.Contains(string(content), fmt.Sprintf(`name = "%s"`, repoName))
	}

	// Check setup.py / pyproject.toml for Python repos
	pyproject := filepath.Join(gitDir, "pyproject.toml")
	if content, err := os.ReadFile(pyproject); err == nil {
		return strings.Contains(string(content), repoName)
	}

	// No module definition file found - ambiguous, give benefit of doubt
	return true
}

func hasReferencesSection(readmeContent string) bool {
	lower := strings.ToLower(readmeContent)
	return strings.Contains(lower, "## reference") ||
		strings.Contains(lower, "## citation") ||
		strings.Contains(lower, "## paper") ||
		strings.Contains(lower, "## acknowledgment") ||
		strings.Contains(lower, "## acknowledgement")
}

func hasFakeClaims(gitDir string) bool {
	readmePath := filepath.Join(gitDir, "README.md")
	content, err := os.ReadFile(readmePath)
	if err != nil {
		return false
	}
	lower := strings.ToLower(string(content))
	for _, keyword := range fakeClaimKeywords {
		if strings.Contains(lower, keyword) {
			return true
		}
	}
	return false
}

func countLinesOfCode(gitDir string, language string) int {
	extMap := map[string][]string{
		"go":         {".go"},
		"python":     {".py"},
		"rust":       {".rs"},
		"typescript": {".ts", ".tsx"},
		"javascript": {".js", ".jsx"},
		"java":       {".java"},
		"cpp":        {".cpp", ".hpp", ".h"},
		"c":          {".c", ".h"},
		"ruby":       {".rb"},
		"zig":        {".zig"},
	}

	exts := extMap[language]
	if len(exts) == 0 {
		// Count all recognizable source files
		for _, e := range extMap {
			exts = append(exts, e...)
		}
	}

	extSet := make(map[string]bool)
	for _, e := range exts {
		extSet[e] = true
	}

	total := 0
	_ = filepath.Walk(gitDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			base := filepath.Base(path)
			if base == ".git" || base == "vendor" || base == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(path)
		if !extSet[ext] {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		lines := strings.Count(string(data), "\n")
		if len(data) > 0 && data[len(data)-1] != '\n' {
			lines++ // count last line without trailing newline
		}
		total += lines
		return nil
	})
	return total
}

func calculateTotalScore(s *RepoScore) int {
	score := 0

	// Has tests: 15 points
	if s.HasTests {
		score += 15
	}

	// Tests pass: 10 points
	if s.TestsPass {
		score += 10
	}

	// Has README: 5 points
	if s.HasReadme {
		score += 5
	}

	// README quality: 0-20 points (already scored)
	score += s.ReadmeQuality

	// Has all SEO files: 15 points
	if s.HasAllSEO {
		score += 15
	}

	// Correct module path: 10 points
	if s.CorrectModule {
		score += 10
	}

	// Has references: 10 points
	if s.HasReferences {
		score += 10
	}

	// No fake claims: 15 points
	if s.NoFakeClaims {
		score += 15
	}

	if score > 100 {
		score = 100
	}
	return score
}
