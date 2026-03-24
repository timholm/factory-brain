package improver

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"

	"github.com/timholm/factory-brain/internal/collector"
	"github.com/timholm/factory-brain/internal/config"
)

const improvePrompt = `You are the engineering lead for an autonomous software factory. Your job is to make it BETTER, not just fix what's broken.

## Factory Architecture

The factory is a Kubernetes-based pipeline:
papers (arXiv) -> embeddings (Ollama) -> candidates (clustering) -> specs (Claude) -> builds (Claude Code) -> GitHub repos

### Key Metrics to Optimize
- **Ship rate**: %% of specs that become shipped repos (higher = better)
- **Build success rate**: %% of builds that pass tests and publish (higher = better)
- **Spec quality**: Average spec score from idea-engine (higher = better)
- **Cost efficiency**: Total LLM cost per shipped repo (lower = better)
- **Throughput**: Repos shipped per day (higher = better)
- **Diversity**: Variety of tools/domains being built (more diverse = better)

### Improvement Areas
1. **Build prompts** — The prompts used by claude-code-factory to generate repos. Better prompts = fewer test failures.
2. **Spec generation** — The prompts in idea-engine that turn paper clusters into product specs. Better specs = better products.
3. **Paper selection** — The embedding similarity thresholds and clustering params. Better selection = more relevant papers.
4. **Model routing** — Which models are used for which tasks. Optimal routing = better cost/quality tradeoff.
5. **Pipeline config** — Concurrency, timeouts, retry policies, resource limits.

## Current Health Data

%s

## Your Task

Analyze the health data and suggest IMPROVEMENTS (not just fixes). For each improvement:
1. What metric will it improve?
2. What's the current value and expected improvement?
3. What EXACT changes need to be made? (file paths, config values, prompt text)
4. How to verify the improvement worked?

Format as JSON array:
[
  {
    "area": "build-prompts|spec-generation|paper-selection|model-routing|pipeline-config",
    "metric": "which metric this improves",
    "current_value": "current metric value",
    "expected_improvement": "expected new value",
    "changes": [{"file": "path", "description": "what to change", "command": "exact command"}],
    "verification": "how to verify it worked"
  }
]`

// Improvement is a suggested long-term improvement.
type Improvement struct {
	Area                string   `json:"area"`
	Metric              string   `json:"metric"`
	CurrentValue        string   `json:"current_value"`
	ExpectedImprovement string   `json:"expected_improvement"`
	Changes             []Change `json:"changes"`
	Verification        string   `json:"verification"`
}

// Change is a specific change to make for an improvement.
type Change struct {
	File        string `json:"file"`
	Description string `json:"description"`
	Command     string `json:"command"`
}

// Improver analyzes the factory and suggests improvements.
type Improver struct {
	cfg *config.Config
}

// New creates a new Improver.
func New(cfg *config.Config) *Improver {
	return &Improver{cfg: cfg}
}

// Suggest generates improvement suggestions based on health data.
func (imp *Improver) Suggest(report *collector.HealthReport) ([]Improvement, string, error) {
	prompt := fmt.Sprintf(improvePrompt, report.FormatForLLM())

	raw, err := imp.callClaude(prompt, 10)
	if err != nil {
		return nil, "", fmt.Errorf("claude improve: %w", err)
	}

	improvements, err := parseImprovements(raw)
	if err != nil {
		return nil, raw, fmt.Errorf("parse improvements: %w", err)
	}

	return improvements, raw, nil
}

func (imp *Improver) callClaude(prompt string, maxTurns int) (string, error) {
	args := []string{
		"-p", prompt,
		"--output-format", "text",
		"--max-turns", fmt.Sprintf("%d", maxTurns),
	}

	cmd := exec.Command(imp.cfg.ClaudeBinary, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("claude cli: %w: %s", err, string(out))
	}

	return strings.TrimSpace(string(out)), nil
}

func parseImprovements(raw string) ([]Improvement, error) {
	// Strip markdown fences
	cleaned := raw
	if idx := strings.Index(cleaned, "```json"); idx >= 0 {
		cleaned = cleaned[idx+7:]
	} else if idx := strings.Index(cleaned, "```"); idx >= 0 {
		cleaned = cleaned[idx+3:]
	}
	if idx := strings.LastIndex(cleaned, "```"); idx >= 0 {
		cleaned = cleaned[:idx]
	}
	cleaned = strings.TrimSpace(cleaned)

	start := strings.Index(cleaned, "[")
	end := strings.LastIndex(cleaned, "]")
	if start < 0 || end <= start {
		return nil, fmt.Errorf("no JSON array found in output")
	}
	cleaned = cleaned[start : end+1]

	var improvements []Improvement
	if err := json.Unmarshal([]byte(cleaned), &improvements); err != nil {
		return nil, fmt.Errorf("parse improvements JSON: %w", err)
	}

	return improvements, nil
}
