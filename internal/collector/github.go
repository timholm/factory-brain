package collector

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// GitHubStats holds stats from the GitHub API.
type GitHubStats struct {
	TotalRepos   int
	RecentPushes []RecentPush
}

// GitHubCollector queries the GitHub API for repository stats.
type GitHubCollector struct {
	token string
	user  string
}

// NewGitHubCollector creates a GitHub stats collector.
func NewGitHubCollector(token, user string) *GitHubCollector {
	return &GitHubCollector{token: token, user: user}
}

type ghRepo struct {
	Name      string    `json:"name"`
	PushedAt  time.Time `json:"pushed_at"`
	Private   bool      `json:"private"`
	Fork      bool      `json:"fork"`
	Default   string    `json:"default_branch"`
}

// GetStats fetches repo count and recent push activity.
func (g *GitHubCollector) GetStats() (*GitHubStats, error) {
	stats := &GitHubStats{}

	repos, err := g.listRepos()
	if err != nil {
		return nil, err
	}

	stats.TotalRepos = len(repos)

	cutoff := time.Now().Add(-24 * time.Hour)
	for _, r := range repos {
		if r.PushedAt.After(cutoff) {
			stats.RecentPushes = append(stats.RecentPushes, RecentPush{
				Repo:     r.Name,
				Branch:   r.Default,
				PushedAt: r.PushedAt,
			})
		}
	}

	return stats, nil
}

func (g *GitHubCollector) listRepos() ([]ghRepo, error) {
	var all []ghRepo
	page := 1

	for {
		url := fmt.Sprintf("https://api.github.com/user/repos?per_page=100&page=%d&sort=pushed", page)
		req, err := http.NewRequest("GET", url, nil)
		if err != nil {
			return nil, err
		}
		if g.token != "" {
			req.Header.Set("Authorization", "Bearer "+g.token)
		}
		req.Header.Set("Accept", "application/vnd.github+json")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("github api: %w", err)
		}

		var repos []ghRepo
		if err := json.NewDecoder(resp.Body).Decode(&repos); err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("decode github response: %w", err)
		}
		resp.Body.Close()

		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("github api returned %d", resp.StatusCode)
		}

		all = append(all, repos...)
		if len(repos) < 100 {
			break
		}
		page++
	}

	return all, nil
}
