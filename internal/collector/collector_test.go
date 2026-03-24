package collector

import (
	"strings"
	"testing"
	"time"
)

func TestParsePodOutput(t *testing.T) {
	raw := `factory-builder-abc123   Running   true   0   2024-01-01T00:00:00Z
factory-embed-def456   CrashLoopBackOff   false   5   2024-01-02T00:00:00Z
`
	pods, err := parsePodOutput(raw)
	if err != nil {
		t.Fatalf("parsePodOutput error: %v", err)
	}
	if len(pods) != 2 {
		t.Fatalf("expected 2 pods, got %d", len(pods))
	}

	if pods[0].Name != "factory-builder-abc123" {
		t.Errorf("expected factory-builder-abc123, got %s", pods[0].Name)
	}
	if pods[0].Status != "Running" {
		t.Errorf("expected Running, got %s", pods[0].Status)
	}
	if pods[0].Restarts != 0 {
		t.Errorf("expected 0 restarts, got %d", pods[0].Restarts)
	}

	if pods[1].Name != "factory-embed-def456" {
		t.Errorf("expected factory-embed-def456, got %s", pods[1].Name)
	}
	if pods[1].Status != "CrashLoopBackOff" {
		t.Errorf("expected CrashLoopBackOff, got %s", pods[1].Status)
	}
	if pods[1].Restarts != 5 {
		t.Errorf("expected 5 restarts, got %d", pods[1].Restarts)
	}
}

func TestParsePodOutput_Empty(t *testing.T) {
	pods, err := parsePodOutput("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(pods) != 0 {
		t.Fatalf("expected 0 pods for empty input, got %d", len(pods))
	}
}

func TestHealthReportFormatForLLM(t *testing.T) {
	report := &HealthReport{
		Timestamp:      time.Date(2026, 3, 23, 12, 0, 0, 0, time.UTC),
		PaperCount:     5000,
		EmbeddingCount: 4500,
		CandidateCount: 200,
		SpecCount:      150,
		BuildsShipped:  80,
		BuildsFailed:   20,
		BuildsQueued:   5,
		SpecsToday:     10,
		SpecsThisWeek:  50,
		AvgSpecScore:   0.75,
		Pods: []PodStatus{
			{Name: "factory-builder-abc", Status: "Running", Ready: "true", Restarts: 0, Age: "2d"},
		},
		ModelDistribution: map[string]int{"sonnet": 100, "haiku": 50},
		CollectionErrors:  []string{"k8s: connection refused"},
	}

	output := report.FormatForLLM()

	checks := []string{
		"Factory Health Report",
		"5000",
		"4500",
		"factory-builder-abc",
		"Running",
		"Shipped: 80",
		"Failed: 20",
		"Specs today: 10",
		"sonnet",
		"connection refused",
	}

	for _, check := range checks {
		if !strings.Contains(output, check) {
			t.Errorf("FormatForLLM missing expected content: %q", check)
		}
	}
}
