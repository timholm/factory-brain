package analyzer

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// mockGitHubClient is a test double for GitHubClient.
type mockGitHubClient struct {
	stats map[string]*GitHubStats
	err   error
}

func (m *mockGitHubClient) GetRepoStats(owner, repo string) (*GitHubStats, error) {
	if m.err != nil {
		return nil, m.err
	}
	key := owner + "/" + repo
	if s, ok := m.stats[key]; ok {
		return s, nil
	}
	return &GitHubStats{}, nil
}

// mockRegistry is a test double for RepoRegistry.
type mockRegistry struct {
	repos []RegisteredRepo
	err   error
}

func (m *mockRegistry) ListShippedRepos() ([]RegisteredRepo, error) {
	return m.repos, m.err
}

// setupTestRepo creates a temporary directory tree that looks like a real repo.
func setupTestRepo(t *testing.T, opts testRepoOpts) string {
	t.Helper()
	dir := t.TempDir()

	if opts.readme != "" {
		writeFile(t, filepath.Join(dir, "README.md"), opts.readme)
	}
	if opts.claudeMD {
		writeFile(t, filepath.Join(dir, "CLAUDE.md"), "# CLAUDE\nInstructions for Claude.")
	}
	if opts.agentsMD {
		writeFile(t, filepath.Join(dir, "AGENTS.md"), "# AGENTS\nAgent instructions.")
	}
	if opts.llmsTxt {
		writeFile(t, filepath.Join(dir, "llms.txt"), "factory-brain: an analyzer")
	}
	if opts.goMod != "" {
		writeFile(t, filepath.Join(dir, "go.mod"), opts.goMod)
	}
	if opts.goFiles > 0 {
		for i := 0; i < opts.goFiles; i++ {
			content := "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hello\")\n}\n"
			writeFile(t, filepath.Join(dir, "cmd", fmtInt(i)+".go"), content)
		}
	}
	if opts.goTestFiles > 0 {
		for i := 0; i < opts.goTestFiles; i++ {
			content := "package main\n\nimport \"testing\"\n\nfunc TestHello(t *testing.T) {\n\tt.Log(\"ok\")\n}\n"
			writeFile(t, filepath.Join(dir, "cmd", fmtInt(i)+"_test.go"), content)
		}
	}
	if opts.pyFiles > 0 {
		for i := 0; i < opts.pyFiles; i++ {
			writeFile(t, filepath.Join(dir, "src", fmtInt(i)+".py"), "print('hello')\n")
		}
	}
	if opts.pyTestFiles > 0 {
		for i := 0; i < opts.pyTestFiles; i++ {
			writeFile(t, filepath.Join(dir, "tests", "test_"+fmtInt(i)+".py"), "def test_ok():\n    assert True\n")
		}
	}
	return dir
}

type testRepoOpts struct {
	readme      string
	claudeMD    bool
	agentsMD    bool
	llmsTxt     bool
	goMod       string
	goFiles     int
	goTestFiles int
	pyFiles     int
	pyTestFiles int
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func fmtInt(i int) string {
	return string(rune('a'+i)) + "file"
}

// --- Tests ---

func TestScoreRepo_PerfectGoRepo(t *testing.T) {
	readme := `# test-repo

A test repository.

## Installation

go install github.com/timholm/test-repo@latest

## Usage

Run it.

## API

Some API docs here.

## Configuration

Config options.

## Testing

Run tests.

## References

Based on the paper "Test Paper" (2024).
`
	dir := setupTestRepo(t, testRepoOpts{
		readme:      readme,
		claudeMD:    true,
		agentsMD:    true,
		llmsTxt:     true,
		goMod:       "module github.com/timholm/test-repo\n\ngo 1.22.0\n",
		goFiles:     3,
		goTestFiles: 2,
	})

	gh := &mockGitHubClient{
		stats: map[string]*GitHubStats{
			"timholm/test-repo": {Stars: 42, Forks: 5},
		},
	}

	score, err := ScoreRepo("test-repo", dir, "timholm", gh)
	if err != nil {
		t.Fatalf("ScoreRepo: %v", err)
	}

	if !score.HasTests {
		t.Error("expected HasTests=true")
	}
	if !score.TestsPass {
		t.Error("expected TestsPass=true")
	}
	if !score.HasReadme {
		t.Error("expected HasReadme=true")
	}
	if score.ReadmeQuality < 10 {
		t.Errorf("expected ReadmeQuality >= 10, got %d", score.ReadmeQuality)
	}
	if !score.HasAllSEO {
		t.Error("expected HasAllSEO=true")
	}
	if !score.CorrectModule {
		t.Error("expected CorrectModule=true")
	}
	if !score.HasReferences {
		t.Error("expected HasReferences=true")
	}
	if !score.NoFakeClaims {
		t.Error("expected NoFakeClaims=true")
	}
	if score.GitHubStars != 42 {
		t.Errorf("expected 42 stars, got %d", score.GitHubStars)
	}
	if score.Language != "go" {
		t.Errorf("expected language=go, got %s", score.Language)
	}
	if score.TotalScore < 80 {
		t.Errorf("expected TotalScore >= 80 for a perfect repo, got %d", score.TotalScore)
	}
	if score.LinesOfCode == 0 {
		t.Error("expected LinesOfCode > 0")
	}
}

func TestScoreRepo_BareMinimum(t *testing.T) {
	dir := setupTestRepo(t, testRepoOpts{
		readme: "# bare\nA bare repo.",
	})

	score, err := ScoreRepo("bare-repo", dir, "timholm", nil)
	if err != nil {
		t.Fatalf("ScoreRepo: %v", err)
	}

	if score.HasTests {
		t.Error("expected HasTests=false for bare repo")
	}
	if score.HasAllSEO {
		t.Error("expected HasAllSEO=false for bare repo")
	}
	if score.HasReferences {
		t.Error("expected HasReferences=false for bare repo")
	}
	if score.TotalScore > 50 {
		t.Errorf("expected low score for bare repo, got %d", score.TotalScore)
	}
}

func TestScoreRepo_FakeClaims(t *testing.T) {
	readme := `# fake-repo

This tool outperforms state-of-the-art with 100% accuracy and zero latency.
`
	dir := setupTestRepo(t, testRepoOpts{
		readme: readme,
	})

	score, err := ScoreRepo("fake-repo", dir, "timholm", nil)
	if err != nil {
		t.Fatalf("ScoreRepo: %v", err)
	}

	if score.NoFakeClaims {
		t.Error("expected NoFakeClaims=false for repo with fake claims")
	}
}

func TestScoreRepo_PythonRepo(t *testing.T) {
	dir := setupTestRepo(t, testRepoOpts{
		readme:      "# pyrepo\n\n## Usage\n\nRun it.\n",
		pyFiles:     5,
		pyTestFiles: 2,
	})

	score, err := ScoreRepo("pyrepo", dir, "timholm", nil)
	if err != nil {
		t.Fatalf("ScoreRepo: %v", err)
	}

	if score.Language != "python" {
		t.Errorf("expected language=python, got %s", score.Language)
	}
	if !score.HasTests {
		t.Error("expected HasTests=true for python repo with test files")
	}
	if score.LinesOfCode == 0 {
		t.Error("expected LinesOfCode > 0 for python repo")
	}
}

func TestScoreRepo_EmptyGitDir(t *testing.T) {
	_, err := ScoreRepo("nope", "", "timholm", nil)
	if err == nil {
		t.Error("expected error for empty gitDir")
	}
}

func TestScoreAllRepos(t *testing.T) {
	dir1 := setupTestRepo(t, testRepoOpts{
		readme:      "# repo-a\n\n## Usage\n\nRun it.\n## References\n\nPaper.",
		claudeMD:    true,
		agentsMD:    true,
		llmsTxt:     true,
		goMod:       "module github.com/timholm/repo-a\n\ngo 1.22.0\n",
		goFiles:     2,
		goTestFiles: 1,
	})
	dir2 := setupTestRepo(t, testRepoOpts{
		readme: "# repo-b\nMinimal.",
	})

	reg := &mockRegistry{
		repos: []RegisteredRepo{
			{Name: "repo-a", Language: "go", GitDir: dir1},
			{Name: "repo-b", Language: "go", GitDir: dir2},
		},
	}

	gh := &mockGitHubClient{stats: map[string]*GitHubStats{}}

	scores, err := ScoreAllRepos(reg, "", "timholm", gh)
	if err != nil {
		t.Fatalf("ScoreAllRepos: %v", err)
	}
	if len(scores) != 2 {
		t.Fatalf("expected 2 scores, got %d", len(scores))
	}

	// repo-a should score higher than repo-b
	if scores[0].TotalScore <= scores[1].TotalScore {
		t.Errorf("expected repo-a (%d) to score higher than repo-b (%d)",
			scores[0].TotalScore, scores[1].TotalScore)
	}
}

func TestIdentifyPatterns(t *testing.T) {
	scores := []*RepoScore{
		{Name: "top-go", Language: "go", TotalScore: 95, HasTests: true, HasReadme: true, HasAllSEO: true},
		{Name: "mid-go", Language: "go", TotalScore: 60, HasTests: true, HasReadme: true},
		{Name: "low-py", Language: "python", TotalScore: 30, HasReadme: true},
		{Name: "bad-py", Language: "python", TotalScore: 20},
	}

	patterns := IdentifyPatterns(scores)

	if patterns.BestLanguage != "go" {
		t.Errorf("expected BestLanguage=go, got %s", patterns.BestLanguage)
	}
	if patterns.WorstLanguage != "python" {
		t.Errorf("expected WorstLanguage=python, got %s", patterns.WorstLanguage)
	}
	if patterns.AvgScore < 50 || patterns.AvgScore > 52 {
		t.Errorf("expected AvgScore ~51.25, got %.2f", patterns.AvgScore)
	}
	if len(patterns.TopRepos) == 0 || patterns.TopRepos[0] != "top-go" {
		t.Errorf("expected top repo to be top-go, got %v", patterns.TopRepos)
	}
	if patterns.MostCommonIssue == "" {
		t.Error("expected MostCommonIssue to be set")
	}
}

func TestIdentifyPatterns_Empty(t *testing.T) {
	patterns := IdentifyPatterns(nil)
	if patterns.AvgScore != 0 {
		t.Errorf("expected AvgScore=0 for empty input, got %.2f", patterns.AvgScore)
	}
}

func TestGenerateTrend(t *testing.T) {
	now := time.Now()

	scores := []*RepoScore{
		{Name: "a", TotalScore: 80, ScoredAt: now.Add(-14 * 24 * time.Hour)},
		{Name: "b", TotalScore: 60, ScoredAt: now.Add(-13 * 24 * time.Hour)},
		{Name: "c", TotalScore: 90, ScoredAt: now.Add(-5 * 24 * time.Hour)},
		{Name: "d", TotalScore: 70, ScoredAt: now.Add(-4 * 24 * time.Hour)},
		{Name: "e", TotalScore: 85, ScoredAt: now},
	}

	trend := GenerateTrend(scores)

	if len(trend.Windows) == 0 {
		t.Fatal("expected at least one trend window")
	}

	// Verify windows are ordered by time
	for i := 1; i < len(trend.Windows); i++ {
		if trend.Windows[i].Start.Before(trend.Windows[i-1].Start) {
			t.Errorf("window %d starts before window %d", i, i-1)
		}
	}

	// Each window should have non-zero count
	for i, w := range trend.Windows {
		if w.Count == 0 {
			t.Errorf("window %d has zero count", i)
		}
		if w.AvgScore <= 0 {
			t.Errorf("window %d has non-positive avg score: %.2f", i, w.AvgScore)
		}
	}

	// Total repos across windows should equal input count
	totalCount := 0
	for _, w := range trend.Windows {
		totalCount += w.Count
	}
	if totalCount != len(scores) {
		t.Errorf("expected total window count=%d, got %d", len(scores), totalCount)
	}
}

func TestGenerateTrend_Empty(t *testing.T) {
	trend := GenerateTrend(nil)
	if len(trend.Windows) != 0 {
		t.Errorf("expected empty windows for nil input, got %d", len(trend.Windows))
	}
}

func TestScoreReadme(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		minScore int
		maxScore int
	}{
		{
			name:     "empty",
			content:  "",
			minScore: 0,
			maxScore: 2,
		},
		{
			name:     "short",
			content:  "# Title\nA short readme.",
			minScore: 1,
			maxScore: 5,
		},
		{
			name: "good",
			content: `# Good Repo

## Installation
Install it.

## Usage
Use it.

## API
The API.

## Configuration
Configure it.

## Testing
Test it.
`,
			minScore: 10,
			maxScore: 20,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			score := scoreReadme(tt.content)
			if score < tt.minScore || score > tt.maxScore {
				t.Errorf("scoreReadme: expected %d-%d, got %d", tt.minScore, tt.maxScore, score)
			}
		})
	}
}

func TestDetectLanguage(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "main.go"), "package main\n")
	writeFile(t, filepath.Join(dir, "lib.go"), "package main\n")
	writeFile(t, filepath.Join(dir, "util.py"), "pass\n")

	lang := detectLanguage(dir)
	if lang != "go" {
		t.Errorf("expected go, got %s", lang)
	}
}

func TestCheckAllSEOFiles(t *testing.T) {
	// Missing files
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "README.md"), "# readme")
	if checkAllSEOFiles(dir) {
		t.Error("expected false when SEO files missing")
	}

	// All present
	dir2 := t.TempDir()
	for _, f := range seoFiles {
		writeFile(t, filepath.Join(dir2, f), "content")
	}
	if !checkAllSEOFiles(dir2) {
		t.Error("expected true when all SEO files present")
	}
}

func TestHasReferencesSection(t *testing.T) {
	if !hasReferencesSection("## References\nSome paper.") {
		t.Error("expected true for ## References")
	}
	if !hasReferencesSection("## Citation\nCite this.") {
		t.Error("expected true for ## Citation")
	}
	if hasReferencesSection("Just some text without references.") {
		t.Error("expected false for text without references")
	}
}

func TestHasFakeClaims(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "README.md"), "This tool achieves 100% accuracy on all benchmarks.")
	if !hasFakeClaims(dir) {
		t.Error("expected true for fake claims")
	}

	dir2 := t.TempDir()
	writeFile(t, filepath.Join(dir2, "README.md"), "This tool provides efficient analysis.")
	if hasFakeClaims(dir2) {
		t.Error("expected false for honest README")
	}
}

func TestCalculateTotalScore(t *testing.T) {
	// Perfect score
	s := &RepoScore{
		HasTests:      true,
		TestsPass:     true,
		HasReadme:     true,
		ReadmeQuality: 20,
		HasAllSEO:     true,
		CorrectModule: true,
		HasReferences: true,
		NoFakeClaims:  true,
	}
	total := calculateTotalScore(s)
	if total != 100 {
		t.Errorf("expected 100 for perfect repo, got %d", total)
	}

	// Zero score
	s2 := &RepoScore{}
	total2 := calculateTotalScore(s2)
	if total2 != 0 {
		t.Errorf("expected 0 for empty repo, got %d", total2)
	}
}

func TestCountLinesOfCode(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "main.go"), "package main\n\nfunc main() {\n}\n")
	writeFile(t, filepath.Join(dir, "lib.go"), "package main\n\nfunc lib() {\n}\n")

	loc := countLinesOfCode(dir, "go")
	if loc != 8 {
		t.Errorf("expected 8 lines of code, got %d", loc)
	}
}
