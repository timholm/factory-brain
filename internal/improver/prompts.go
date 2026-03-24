// Package improver analyzes build failure patterns from the factory's SQLite
// registry and uses Claude to suggest prompt improvements that prevent
// recurring failures.
package improver

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/timholm/factory-brain/internal/collector"
	"github.com/timholm/factory-brain/internal/config"
)

// ---------------------------------------------------------------------------
// Original stub types — kept for backward compat with callers.
// ---------------------------------------------------------------------------

// PromptSuggestion is a recommended improvement to a system prompt.
type PromptSuggestion struct {
	Component string
	Current   string
	Suggested string
	Rationale string
}

// PromptImprover analyzes build outcomes and suggests prompt improvements.
type PromptImprover struct {
	cfg *config.Config
}

// NewPromptImprover creates a new PromptImprover.
func NewPromptImprover(cfg *config.Config) *PromptImprover {
	return &PromptImprover{cfg: cfg}
}

// Suggest analyzes recent build data and returns prompt improvement suggestions.
func (pi *PromptImprover) Suggest(report *collector.HealthReport) ([]PromptSuggestion, error) {
	var suggestions []PromptSuggestion

	if report.BuildsFailed > report.BuildsShipped {
		suggestions = append(suggestions, PromptSuggestion{
			Component: "build-agent",
			Rationale: "More builds failing than shipping — prompts may need tighter constraints",
		})
	}

	if report.AvgSpecScore < 0.5 && report.SpecsThisWeek > 0 {
		suggestions = append(suggestions, PromptSuggestion{
			Component: "idea-engine",
			Rationale: "Average spec score below 0.5 — idea generation prompts need refinement",
		})
	}

	return suggestions, nil
}

// ---------------------------------------------------------------------------
// Failure-pattern analysis and automatic prompt improvement engine.
// ---------------------------------------------------------------------------

// FailurePattern represents a category of build failure with frequency and
// example error messages.
type FailurePattern struct {
	Category      string   `json:"category"`      // "test_failure", "compilation", "missing_files", "wrong_module_path"
	Count         int      `json:"count"`          // how many builds failed with this pattern
	Examples      []string `json:"examples"`       // sample error messages
	AffectedRepos []string `json:"affected_repos"` // repos that hit this failure
}

// PromptChange represents a suggested modification to a factory prompt file.
type PromptChange struct {
	File       string `json:"file"`        // e.g. "build.md.tmpl", "seo.md.tmpl", "review.md.tmpl"
	Reason     string `json:"reason"`      // why this change is needed
	OldContent string `json:"old_content"` // existing content (empty for new additions)
	NewContent string `json:"new_content"` // replacement content
}

// ClaudeClient abstracts calls to Claude so tests can inject a mock.
type ClaudeClient interface {
	Complete(systemPrompt, userPrompt string) (string, error)
}

// ---------------------------------------------------------------------------
// HTTP Claude client — real Anthropic Messages API.
// ---------------------------------------------------------------------------

// claudeResponse is the Anthropic messages API response.
type claudeResponse struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

// HTTPClaudeClient calls the real Anthropic Messages API.
type HTTPClaudeClient struct {
	APIKey     string
	Model      string
	MaxTokens  int
	HTTPClient *http.Client
}

// NewHTTPClaudeClient returns a client configured from the environment.
// It reads ANTHROPIC_API_KEY and optionally ANTHROPIC_MODEL.
func NewHTTPClaudeClient() (*HTTPClaudeClient, error) {
	key := os.Getenv("ANTHROPIC_API_KEY")
	if key == "" {
		return nil, fmt.Errorf("ANTHROPIC_API_KEY not set")
	}
	model := os.Getenv("ANTHROPIC_MODEL")
	if model == "" {
		model = "claude-sonnet-4-20250514"
	}
	return &HTTPClaudeClient{
		APIKey:    key,
		Model:     model,
		MaxTokens: 4096,
		HTTPClient: &http.Client{
			Timeout: 120 * time.Second,
		},
	}, nil
}

// Complete sends a system+user prompt to Claude and returns the text response.
func (c *HTTPClaudeClient) Complete(systemPrompt, userPrompt string) (string, error) {
	type msg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	reqBody := struct {
		Model     string `json:"model"`
		MaxTokens int    `json:"max_tokens"`
		System    string `json:"system"`
		Messages  []msg  `json:"messages"`
	}{
		Model:     c.Model,
		MaxTokens: c.MaxTokens,
		System:    systemPrompt,
		Messages:  []msg{{Role: "user", Content: userPrompt}},
	}

	body, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequest("POST", "https://api.anthropic.com/v1/messages", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", c.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("claude request: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("claude API error %d: %s", resp.StatusCode, string(respBytes))
	}

	var cResp claudeResponse
	if err := json.Unmarshal(respBytes, &cResp); err != nil {
		return "", fmt.Errorf("unmarshal response: %w", err)
	}
	if len(cResp.Content) == 0 {
		return "", fmt.Errorf("empty response from Claude")
	}
	return cResp.Content[0].Text, nil
}

// ---------------------------------------------------------------------------
// Error categorization.
// ---------------------------------------------------------------------------

// maxExamplesPerCategory caps how many error examples we store per category.
const maxExamplesPerCategory = 5

// categoryPatterns maps failure categories to substrings found in error logs.
var categoryPatterns = map[string][]string{
	"test_failure":      {"FAIL", "--- FAIL", "test failed", "panic: test", "assert", "expected", "got"},
	"compilation":       {"cannot find package", "undefined:", "syntax error", "cannot use", "imported and not used", "declared and not used", "does not compile"},
	"missing_files":     {"no such file or directory", "file not found", "missing", "does not exist", "open "},
	"wrong_module_path": {"module", "go.mod", "require", "invalid module path", "cannot find module", "unknown import path"},
}

// categorizeError returns the best-matching failure category for an error log.
func categorizeError(errorLog string) string {
	lower := strings.ToLower(errorLog)
	best := ""
	bestScore := 0
	for cat, patterns := range categoryPatterns {
		score := 0
		for _, p := range patterns {
			if strings.Contains(lower, strings.ToLower(p)) {
				score++
			}
		}
		if score > bestScore {
			bestScore = score
			best = cat
		}
	}
	if best == "" {
		return "unknown"
	}
	return best
}

// truncate returns at most maxLen characters of s.
func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

// ---------------------------------------------------------------------------
// Core public API.
// ---------------------------------------------------------------------------

// AnalyzeFailurePatterns reads the factory's SQLite registry and groups
// failed builds by failure category. The dbPath should be a path to the
// factory.db file (e.g. /srv/factory/factory.db).
func AnalyzeFailurePatterns(dbPath string) ([]FailurePattern, error) {
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping database: %w", err)
	}

	rows, err := db.Query(`
		SELECT COALESCE(repo_name, ''), COALESCE(error_log, '')
		FROM builds
		WHERE status = 'failed' AND error_log != ''
		ORDER BY created_at DESC
		LIMIT 500
	`)
	if err != nil {
		return nil, fmt.Errorf("query failed builds: %w", err)
	}
	defer rows.Close()

	type bucket struct {
		count    int
		examples []string
		repos    map[string]bool
	}
	buckets := make(map[string]*bucket)

	for rows.Next() {
		var repoName, errorLog string
		if err := rows.Scan(&repoName, &errorLog); err != nil {
			return nil, fmt.Errorf("scan row: %w", err)
		}

		cat := categorizeError(errorLog)
		b, ok := buckets[cat]
		if !ok {
			b = &bucket{repos: make(map[string]bool)}
			buckets[cat] = b
		}
		b.count++
		if len(b.examples) < maxExamplesPerCategory {
			b.examples = append(b.examples, truncate(errorLog, 500))
		}
		b.repos[repoName] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate rows: %w", err)
	}

	patterns := make([]FailurePattern, 0, len(buckets))
	for cat, b := range buckets {
		repos := make([]string, 0, len(b.repos))
		for r := range b.repos {
			repos = append(repos, r)
		}
		patterns = append(patterns, FailurePattern{
			Category:      cat,
			Count:         b.count,
			Examples:      b.examples,
			AffectedRepos: repos,
		})
	}
	return patterns, nil
}

// buildImprovementPrompt constructs the prompt sent to Claude with the
// failure pattern data.
func buildImprovementPrompt(patterns []FailurePattern) string {
	var sb strings.Builder
	sb.WriteString("Here are the most common build failure patterns from our automated software factory.\n\n")
	for i, p := range patterns {
		fmt.Fprintf(&sb, "## Failure Category %d: %s (%d occurrences)\n", i+1, p.Category, p.Count)
		fmt.Fprintf(&sb, "Affected repos: %s\n\n", strings.Join(p.AffectedRepos, ", "))
		sb.WriteString("Example errors:\n")
		for _, ex := range p.Examples {
			fmt.Fprintf(&sb, "```\n%s\n```\n", ex)
		}
		sb.WriteString("\n")
	}
	sb.WriteString(`For each failure category, suggest specific changes to our build prompt templates.
We have three prompt templates:
- build.md.tmpl — the main build/generation prompt
- seo.md.tmpl — the SEO optimization prompt
- review.md.tmpl — the code review prompt

Respond with a JSON array of objects, each with these fields:
- "file": which template file to change
- "reason": why this change prevents the failure
- "old_content": the text to find and replace (use "" if adding new content)
- "new_content": the replacement or addition text

Respond ONLY with the JSON array, no markdown fences, no explanation outside the JSON.`)
	return sb.String()
}

const improvementSystemPrompt = `You are a build-prompt optimization engine for an automated software factory.
Your job is to analyze recurring build failures and suggest precise, targeted
changes to the factory's prompt templates that will prevent those failures
in future builds. Be specific and actionable. Each suggestion must include
the exact text to change.`

// SuggestPromptImprovements sends failure patterns to Claude and parses
// the suggested prompt changes.
func SuggestPromptImprovements(patterns []FailurePattern, client ClaudeClient) ([]PromptChange, error) {
	if len(patterns) == 0 {
		return nil, nil
	}

	userPrompt := buildImprovementPrompt(patterns)
	rawResp, err := client.Complete(improvementSystemPrompt, userPrompt)
	if err != nil {
		return nil, fmt.Errorf("claude completion: %w", err)
	}

	// Strip markdown code fences if Claude wraps the JSON.
	cleaned := strings.TrimSpace(rawResp)
	cleaned = strings.TrimPrefix(cleaned, "```json")
	cleaned = strings.TrimPrefix(cleaned, "```")
	cleaned = strings.TrimSuffix(cleaned, "```")
	cleaned = strings.TrimSpace(cleaned)

	var changes []PromptChange
	if err := json.Unmarshal([]byte(cleaned), &changes); err != nil {
		return nil, fmt.Errorf("parse prompt changes: %w (raw response: %s)", err, truncate(rawResp, 300))
	}

	// Validate: only allow known template files.
	allowed := map[string]bool{
		"build.md.tmpl":  true,
		"seo.md.tmpl":    true,
		"review.md.tmpl": true,
	}
	var valid []PromptChange
	for _, c := range changes {
		if allowed[c.File] {
			valid = append(valid, c)
		}
	}
	return valid, nil
}

// ApplyPromptChanges writes updated prompt content to disk. For each change,
// if OldContent is non-empty it performs a find-and-replace; otherwise it
// appends the new content to the file.
func ApplyPromptChanges(changes []PromptChange, promptsDir string) error {
	for _, c := range changes {
		path := filepath.Join(promptsDir, c.File)

		existing, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("read %s: %w", c.File, err)
		}

		var newContent string
		if c.OldContent != "" && len(existing) > 0 {
			content := string(existing)
			if !strings.Contains(content, c.OldContent) {
				// OldContent not found — append instead.
				newContent = content + "\n" + c.NewContent + "\n"
			} else {
				newContent = strings.Replace(content, c.OldContent, c.NewContent, 1)
			}
		} else if len(existing) > 0 {
			newContent = string(existing) + "\n" + c.NewContent + "\n"
		} else {
			newContent = c.NewContent + "\n"
		}

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("mkdir for %s: %w", c.File, err)
		}
		if err := os.WriteFile(path, []byte(newContent), 0o644); err != nil {
			return fmt.Errorf("write %s: %w", c.File, err)
		}
	}
	return nil
}

// CommitPromptChanges stages and commits updated prompts in the given repo
// directory. Returns the commit hash on success.
func CommitPromptChanges(repoDir string, changes []PromptChange) (string, error) {
	if len(changes) == 0 {
		return "", nil
	}

	files := make([]string, 0, len(changes))
	seen := make(map[string]bool)
	for _, c := range changes {
		rel := filepath.Join("prompts", c.File)
		if !seen[rel] {
			files = append(files, rel)
			seen[rel] = true
		}
	}

	addCmd := exec.Command("git", append([]string{"add"}, files...)...)
	addCmd.Dir = repoDir
	if out, err := addCmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("git add: %s: %w", string(out), err)
	}

	var reasons []string
	for _, c := range changes {
		reasons = append(reasons, fmt.Sprintf("- %s: %s", c.File, c.Reason))
	}
	msg := fmt.Sprintf("auto-improve: update prompts based on failure analysis\n\n%s", strings.Join(reasons, "\n"))

	commitCmd := exec.Command("git", "commit", "-m", msg)
	commitCmd.Dir = repoDir
	if out, err := commitCmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("git commit: %s: %w", string(out), err)
	}

	hashCmd := exec.Command("git", "rev-parse", "HEAD")
	hashCmd.Dir = repoDir
	out, err := hashCmd.Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// Run is the top-level entry point: analyze -> suggest -> apply -> commit.
func Run(dbPath, promptsDir, repoDir string, client ClaudeClient) error {
	patterns, err := AnalyzeFailurePatterns(dbPath)
	if err != nil {
		return fmt.Errorf("analyze: %w", err)
	}
	if len(patterns) == 0 {
		return nil
	}

	changes, err := SuggestPromptImprovements(patterns, client)
	if err != nil {
		return fmt.Errorf("suggest: %w", err)
	}
	if len(changes) == 0 {
		return nil
	}

	if err := ApplyPromptChanges(changes, promptsDir); err != nil {
		return fmt.Errorf("apply: %w", err)
	}

	hash, err := CommitPromptChanges(repoDir, changes)
	if err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	if hash != "" {
		fmt.Printf("committed prompt improvements: %s\n", hash)
	}
	return nil
}
