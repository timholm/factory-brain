package collector

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// RouterStats holds stats from the LLM router.
type RouterStats struct {
	TotalRequests     int
	CostToday         float64
	ModelDistribution map[string]int
	Backends          []RouterBackend
}

// RouterCollector queries the LLM router for health and usage stats.
type RouterCollector struct {
	baseURL string
	client  *http.Client
}

// NewRouterCollector creates a collector for the given router URL.
func NewRouterCollector(baseURL string) *RouterCollector {
	return &RouterCollector{
		baseURL: baseURL,
		client:  &http.Client{Timeout: 10 * time.Second},
	}
}

// GetStats fetches stats and backend health from the router.
func (r *RouterCollector) GetStats() (*RouterStats, error) {
	stats := &RouterStats{
		ModelDistribution: make(map[string]int),
	}

	// Fetch /stats
	if err := r.fetchStats(stats); err != nil {
		return nil, fmt.Errorf("fetch router stats: %w", err)
	}

	// Fetch /v1/backends
	if err := r.fetchBackends(stats); err != nil {
		// Non-fatal: we got stats at least
		stats.Backends = nil
	}

	return stats, nil
}

func (r *RouterCollector) fetchStats(stats *RouterStats) error {
	resp, err := r.client.Get(r.baseURL + "/stats")
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return fmt.Errorf("router /stats returned %d", resp.StatusCode)
	}

	var data struct {
		TotalRequests     int            `json:"total_requests"`
		CostToday         float64        `json:"cost_today"`
		ModelDistribution map[string]int `json:"model_distribution"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return fmt.Errorf("decode router stats: %w", err)
	}

	stats.TotalRequests = data.TotalRequests
	stats.CostToday = data.CostToday
	stats.ModelDistribution = data.ModelDistribution

	return nil
}

func (r *RouterCollector) fetchBackends(stats *RouterStats) error {
	resp, err := r.client.Get(r.baseURL + "/v1/backends")
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return fmt.Errorf("router /v1/backends returned %d", resp.StatusCode)
	}

	var backends []struct {
		Name    string `json:"name"`
		Model   string `json:"model"`
		Healthy bool   `json:"healthy"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&backends); err != nil {
		return fmt.Errorf("decode backends: %w", err)
	}

	for _, b := range backends {
		stats.Backends = append(stats.Backends, RouterBackend{
			Name:    b.Name,
			Model:   b.Model,
			Healthy: b.Healthy,
		})
	}

	return nil
}
