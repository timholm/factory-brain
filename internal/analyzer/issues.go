package analyzer

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Severity levels for issues.
const (
	SeverityCritical = "critical"
	SeverityWarning  = "warning"
	SeverityInfo     = "info"
)

// Issue represents a problem found by the analyzer with its fix.
type Issue struct {
	Severity    string `json:"severity"`
	Component   string `json:"component"`
	Description string `json:"issue"`
	Suggestion  string `json:"suggestion,omitempty"`
	FixCommand  string `json:"fix_command,omitempty"`
	Explanation string `json:"explanation,omitempty"`
}

// Analysis is the complete output from a diagnostic run.
type Analysis struct {
	Issues    []Issue `json:"issues"`
	Summary   string  `json:"summary"`
	RawOutput string  `json:"-"`
}

// ParseIssues extracts structured issues from Claude's response.
// It looks for a JSON array in the output, handling markdown code blocks.
func ParseIssues(raw string) ([]Issue, error) {
	// Strip markdown code fences if present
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

	// Try to find JSON array
	start := strings.Index(cleaned, "[")
	end := strings.LastIndex(cleaned, "]")
	if start >= 0 && end > start {
		cleaned = cleaned[start : end+1]
	}

	var issues []Issue
	if err := json.Unmarshal([]byte(cleaned), &issues); err != nil {
		return nil, fmt.Errorf("parse issues JSON: %w\nraw: %s", err, truncate(raw, 500))
	}
	return issues, nil
}

// CriticalCount returns the number of critical issues.
func (a *Analysis) CriticalCount() int {
	n := 0
	for _, i := range a.Issues {
		if i.Severity == SeverityCritical {
			n++
		}
	}
	return n
}

// WarningCount returns the number of warning issues.
func (a *Analysis) WarningCount() int {
	n := 0
	for _, i := range a.Issues {
		if i.Severity == SeverityWarning {
			n++
		}
	}
	return n
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
