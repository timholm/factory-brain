package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Server is the HTTP API server for factory-brain.
type Server struct {
	reportsDir string
	dbPath     string
	logger     *log.Logger
	mux        *http.ServeMux
}

// New creates a new Server.
func New(reportsDir, dbPath string) *Server {
	s := &Server{
		reportsDir: reportsDir,
		dbPath:     dbPath,
		logger:     log.New(os.Stderr, "[api] ", log.LstdFlags),
	}
	s.mux = http.NewServeMux()
	s.registerRoutes()
	return s
}

// ListenAndServe starts the HTTP server on the given address.
func (s *Server) ListenAndServe(addr string) error {
	s.logger.Printf("starting server on %s", addr)
	return http.ListenAndServe(addr, s.mux)
}

// ServeHTTP implements http.Handler so the server can be used in tests.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("/health", s.handleHealth)
	s.mux.HandleFunc("/report", s.handleReport)
	s.mux.HandleFunc("/reports", s.handleReports)
	s.mux.HandleFunc("/issues", s.handleIssues)
	s.mux.HandleFunc("/fixes", s.handleFixes)
	s.mux.HandleFunc("/stats", s.handleStats)
	s.mux.HandleFunc("/quality", s.handleQuality)
	s.mux.HandleFunc("/costs", s.handleCosts)
	s.mux.HandleFunc("/", s.handleDashboard)
}

// ---------- Response helpers ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// ---------- Endpoint handlers ----------

// GET /health
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	status := "ok"
	checks := map[string]string{
		"reports_dir": "ok",
		"database":    "ok",
	}

	if _, err := os.Stat(s.reportsDir); err != nil {
		checks["reports_dir"] = fmt.Sprintf("error: %v", err)
		status = "degraded"
	}

	if s.dbPath != "" {
		if _, err := os.Stat(s.dbPath); err != nil {
			checks["database"] = fmt.Sprintf("error: %v", err)
			status = "degraded"
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":    status,
		"timestamp": time.Now().UTC().Format(time.RFC3339),
		"checks":    checks,
	})
}

// ReportEntry is a report file with its date and path.
type ReportEntry struct {
	Date     string `json:"date"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
}

// GET /reports — list all reports with dates.
func (s *Server) handleReports(w http.ResponseWriter, r *http.Request) {
	entries, err := os.ReadDir(s.reportsDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("read reports dir: %v", err))
		return
	}

	var reports []ReportEntry
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".md") && !strings.HasSuffix(name, ".json") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		date := extractDate(name)
		reports = append(reports, ReportEntry{
			Date:     date,
			Filename: name,
			Size:     info.Size(),
		})
	}

	sort.Slice(reports, func(i, j int) bool {
		return reports[i].Date > reports[j].Date
	})

	writeJSON(w, http.StatusOK, reports)
}

// extractDate pulls a YYYY-MM-DD date from a filename like "report-2026-03-23.md".
func extractDate(filename string) string {
	parts := strings.Split(filename, "-")
	for i := 0; i+2 < len(parts); i++ {
		if len(parts[i]) == 4 && len(parts[i+1]) == 2 && len(parts[i+2]) >= 2 {
			day := parts[i+2]
			if idx := strings.Index(day, "."); idx > 0 {
				day = day[:idx]
			}
			candidate := parts[i] + "-" + parts[i+1] + "-" + day
			if _, err := time.Parse("2006-01-02", candidate); err == nil {
				return candidate
			}
		}
	}
	return filename
}

// GET /report — latest daily report as JSON with markdown content.
func (s *Server) handleReport(w http.ResponseWriter, r *http.Request) {
	entries, err := os.ReadDir(s.reportsDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("read reports dir: %v", err))
		return
	}

	var mdFiles []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			mdFiles = append(mdFiles, e.Name())
		}
	}
	if len(mdFiles) == 0 {
		writeError(w, http.StatusNotFound, "no reports found")
		return
	}

	sort.Strings(mdFiles)
	latest := mdFiles[len(mdFiles)-1]

	content, err := os.ReadFile(filepath.Join(s.reportsDir, latest))
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("read report: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"filename": latest,
		"date":     extractDate(latest),
		"content":  string(content),
	})
}

// Issue represents an active issue tracked by factory-brain.
type Issue struct {
	ID        int       `json:"id"`
	RepoName  string    `json:"repo_name"`
	Severity  string    `json:"severity"`
	Summary   string    `json:"summary"`
	CreatedAt time.Time `json:"created_at"`
	Status    string    `json:"status"`
}

// GET /issues — current active issues.
func (s *Server) handleIssues(w http.ResponseWriter, r *http.Request) {
	if s.dbPath == "" {
		writeJSON(w, http.StatusOK, []Issue{})
		return
	}

	db, err := sql.Open("sqlite3", s.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("open db: %v", err))
		return
	}
	defer db.Close()

	rows, err := db.Query(`
		SELECT id, COALESCE(repo_name, ''), COALESCE(severity, 'medium'),
		       COALESCE(summary, ''), created_at, COALESCE(status, 'open')
		FROM issues
		WHERE status IN ('open', 'investigating')
		ORDER BY created_at DESC
		LIMIT 50
	`)
	if err != nil {
		// Table might not exist yet — return empty
		writeJSON(w, http.StatusOK, []Issue{})
		return
	}
	defer rows.Close()

	var issues []Issue
	for rows.Next() {
		var issue Issue
		var createdAt string
		if err := rows.Scan(&issue.ID, &issue.RepoName, &issue.Severity, &issue.Summary, &createdAt, &issue.Status); err != nil {
			continue
		}
		issue.CreatedAt, _ = time.Parse(time.RFC3339, createdAt)
		issues = append(issues, issue)
	}
	if issues == nil {
		issues = []Issue{}
	}
	writeJSON(w, http.StatusOK, issues)
}

// Fix represents a fix applied by factory-brain.
type Fix struct {
	ID        int       `json:"id"`
	RepoName  string    `json:"repo_name"`
	IssueID   int       `json:"issue_id"`
	Summary   string    `json:"summary"`
	AppliedAt time.Time `json:"applied_at"`
	Success   bool      `json:"success"`
}

// GET /fixes — recent fixes applied (last 24h).
func (s *Server) handleFixes(w http.ResponseWriter, r *http.Request) {
	if s.dbPath == "" {
		writeJSON(w, http.StatusOK, []Fix{})
		return
	}

	db, err := sql.Open("sqlite3", s.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("open db: %v", err))
		return
	}
	defer db.Close()

	cutoff := time.Now().Add(-24 * time.Hour).Format(time.RFC3339)
	rows, err := db.Query(`
		SELECT id, COALESCE(repo_name, ''), COALESCE(issue_id, 0),
		       COALESCE(summary, ''), applied_at, COALESCE(success, 0)
		FROM fixes
		WHERE applied_at >= ?
		ORDER BY applied_at DESC
	`, cutoff)
	if err != nil {
		writeJSON(w, http.StatusOK, []Fix{})
		return
	}
	defer rows.Close()

	var fixes []Fix
	for rows.Next() {
		var fix Fix
		var appliedAt string
		var success int
		if err := rows.Scan(&fix.ID, &fix.RepoName, &fix.IssueID, &fix.Summary, &appliedAt, &success); err != nil {
			continue
		}
		fix.AppliedAt, _ = time.Parse(time.RFC3339, appliedAt)
		fix.Success = success != 0
		fixes = append(fixes, fix)
	}
	if fixes == nil {
		fixes = []Fix{}
	}
	writeJSON(w, http.StatusOK, fixes)
}

// Stats holds aggregate metrics.
type Stats struct {
	ShipRate     float64 `json:"ship_rate"`
	QualityScore float64 `json:"quality_score"`
	TotalCost    float64 `json:"total_cost"`
	CostToday    float64 `json:"cost_today"`
	BuildsTotal  int     `json:"builds_total"`
	BuildsShipped int    `json:"builds_shipped"`
	BuildsFailed  int    `json:"builds_failed"`
	SpecsTotal    int    `json:"specs_total"`
}

// GET /stats — aggregate metrics.
func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	stats := Stats{}

	if s.dbPath == "" {
		writeJSON(w, http.StatusOK, stats)
		return
	}

	db, err := sql.Open("sqlite3", s.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("open db: %v", err))
		return
	}
	defer db.Close()

	_ = db.QueryRow("SELECT COUNT(*) FROM builds").Scan(&stats.BuildsTotal)
	_ = db.QueryRow("SELECT COUNT(*) FROM builds WHERE status = 'shipped'").Scan(&stats.BuildsShipped)
	_ = db.QueryRow("SELECT COUNT(*) FROM builds WHERE status = 'failed'").Scan(&stats.BuildsFailed)
	_ = db.QueryRow("SELECT COUNT(*) FROM specs").Scan(&stats.SpecsTotal)
	_ = db.QueryRow("SELECT COALESCE(SUM(cost), 0) FROM costs").Scan(&stats.TotalCost)
	_ = db.QueryRow("SELECT COALESCE(SUM(cost), 0) FROM costs WHERE date >= date('now')").Scan(&stats.CostToday)
	_ = db.QueryRow("SELECT COALESCE(AVG(score), 0) FROM quality").Scan(&stats.QualityScore)

	if stats.BuildsTotal > 0 {
		stats.ShipRate = float64(stats.BuildsShipped) / float64(stats.BuildsTotal) * 100
	}

	writeJSON(w, http.StatusOK, stats)
}

// QualityEntry is a per-repo quality score.
type QualityEntry struct {
	RepoName string  `json:"repo_name"`
	Score    float64 `json:"score"`
	Grade    string  `json:"grade"`
	CheckedAt string `json:"checked_at"`
}

// GET /quality — per-repo quality scores.
func (s *Server) handleQuality(w http.ResponseWriter, r *http.Request) {
	if s.dbPath == "" {
		writeJSON(w, http.StatusOK, []QualityEntry{})
		return
	}

	db, err := sql.Open("sqlite3", s.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("open db: %v", err))
		return
	}
	defer db.Close()

	rows, err := db.Query(`
		SELECT COALESCE(repo_name, ''), COALESCE(score, 0),
		       COALESCE(grade, ''), COALESCE(checked_at, '')
		FROM quality
		ORDER BY score DESC
	`)
	if err != nil {
		writeJSON(w, http.StatusOK, []QualityEntry{})
		return
	}
	defer rows.Close()

	var entries []QualityEntry
	for rows.Next() {
		var e QualityEntry
		if err := rows.Scan(&e.RepoName, &e.Score, &e.Grade, &e.CheckedAt); err != nil {
			continue
		}
		entries = append(entries, e)
	}
	if entries == nil {
		entries = []QualityEntry{}
	}
	writeJSON(w, http.StatusOK, entries)
}

// CostEntry is a cost breakdown entry.
type CostEntry struct {
	Category string  `json:"category"`
	Amount   float64 `json:"amount"`
	Date     string  `json:"date"`
}

// GET /costs — cost breakdown.
func (s *Server) handleCosts(w http.ResponseWriter, r *http.Request) {
	if s.dbPath == "" {
		writeJSON(w, http.StatusOK, []CostEntry{})
		return
	}

	db, err := sql.Open("sqlite3", s.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("open db: %v", err))
		return
	}
	defer db.Close()

	rows, err := db.Query(`
		SELECT COALESCE(category, 'unknown'), COALESCE(cost, 0), COALESCE(date, '')
		FROM costs
		ORDER BY date DESC
		LIMIT 100
	`)
	if err != nil {
		writeJSON(w, http.StatusOK, []CostEntry{})
		return
	}
	defer rows.Close()

	var entries []CostEntry
	for rows.Next() {
		var e CostEntry
		if err := rows.Scan(&e.Category, &e.Amount, &e.Date); err != nil {
			continue
		}
		entries = append(entries, e)
	}
	if entries == nil {
		entries = []CostEntry{}
	}
	writeJSON(w, http.StatusOK, entries)
}

// GET / — HTML dashboard.
func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	// Gather data for the dashboard
	dash := s.gatherDashboardData()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, renderDashboard(dash))
}

// dashboardData is the data rendered into the HTML dashboard.
type dashboardData struct {
	Timestamp     string
	Components    []componentStatus
	SpecsToday    int
	BuildsToday   int
	Shipped       int
	Failed        int
	QualityScore  float64
	QualityGrade  string
	CostToday     float64
	CostTotal     float64
	Issues        []Issue
	Fixes         []Fix
}

type componentStatus struct {
	Name   string
	Status string // "green", "yellow", "red"
}

func (s *Server) gatherDashboardData() dashboardData {
	d := dashboardData{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Components: []componentStatus{
			{Name: "API Server", Status: "green"},
			{Name: "Reports Dir", Status: "green"},
			{Name: "Database", Status: "green"},
			{Name: "Build Pipeline", Status: "green"},
			{Name: "LLM Router", Status: "green"},
		},
	}

	if _, err := os.Stat(s.reportsDir); err != nil {
		d.Components[1].Status = "red"
	}

	if s.dbPath == "" {
		d.Components[2].Status = "yellow"
		return d
	}

	if _, err := os.Stat(s.dbPath); err != nil {
		d.Components[2].Status = "red"
		return d
	}

	db, err := sql.Open("sqlite3", s.dbPath)
	if err != nil {
		d.Components[2].Status = "red"
		return d
	}
	defer db.Close()

	_ = db.QueryRow("SELECT COUNT(*) FROM specs WHERE date >= date('now')").Scan(&d.SpecsToday)
	_ = db.QueryRow("SELECT COUNT(*) FROM builds WHERE date >= date('now')").Scan(&d.BuildsToday)
	_ = db.QueryRow("SELECT COUNT(*) FROM builds WHERE status = 'shipped'").Scan(&d.Shipped)
	_ = db.QueryRow("SELECT COUNT(*) FROM builds WHERE status = 'failed'").Scan(&d.Failed)
	_ = db.QueryRow("SELECT COALESCE(AVG(score), 0) FROM quality").Scan(&d.QualityScore)
	_ = db.QueryRow("SELECT COALESCE(SUM(cost), 0) FROM costs WHERE date >= date('now')").Scan(&d.CostToday)
	_ = db.QueryRow("SELECT COALESCE(SUM(cost), 0) FROM costs").Scan(&d.CostTotal)

	d.QualityGrade = scoreToGrade(d.QualityScore)

	if d.Failed > 0 && d.Shipped == 0 {
		d.Components[3].Status = "red"
	} else if d.Failed > 0 {
		d.Components[3].Status = "yellow"
	}

	// Load recent issues (limit 5)
	issueRows, err := db.Query(`
		SELECT id, COALESCE(repo_name, ''), COALESCE(severity, 'medium'),
		       COALESCE(summary, ''), created_at, COALESCE(status, 'open')
		FROM issues WHERE status IN ('open', 'investigating')
		ORDER BY created_at DESC LIMIT 5
	`)
	if err == nil {
		defer issueRows.Close()
		for issueRows.Next() {
			var issue Issue
			var createdAt string
			if err := issueRows.Scan(&issue.ID, &issue.RepoName, &issue.Severity, &issue.Summary, &createdAt, &issue.Status); err == nil {
				issue.CreatedAt, _ = time.Parse(time.RFC3339, createdAt)
				d.Issues = append(d.Issues, issue)
			}
		}
	}

	// Load recent fixes (limit 5)
	cutoff := time.Now().Add(-24 * time.Hour).Format(time.RFC3339)
	fixRows, err := db.Query(`
		SELECT id, COALESCE(repo_name, ''), COALESCE(issue_id, 0),
		       COALESCE(summary, ''), applied_at, COALESCE(success, 0)
		FROM fixes WHERE applied_at >= ? ORDER BY applied_at DESC LIMIT 5
	`, cutoff)
	if err == nil {
		defer fixRows.Close()
		for fixRows.Next() {
			var fix Fix
			var appliedAt string
			var success int
			if err := fixRows.Scan(&fix.ID, &fix.RepoName, &fix.IssueID, &fix.Summary, &appliedAt, &success); err == nil {
				fix.AppliedAt, _ = time.Parse(time.RFC3339, appliedAt)
				fix.Success = success != 0
				d.Fixes = append(d.Fixes, fix)
			}
		}
	}

	return d
}

func scoreToGrade(score float64) string {
	switch {
	case score >= 90:
		return "A"
	case score >= 80:
		return "B"
	case score >= 70:
		return "C"
	case score >= 60:
		return "D"
	default:
		return "F"
	}
}

func renderDashboard(d dashboardData) string {
	// Build component rows
	var componentRows string
	for _, c := range d.Components {
		color := "#00ff88"
		symbol := "●"
		if c.Status == "yellow" {
			color = "#ffaa00"
		} else if c.Status == "red" {
			color = "#ff4444"
		}
		componentRows += fmt.Sprintf(
			`<div class="comp"><span style="color:%s">%s</span> %s</div>`,
			color, symbol, escapeHTML(c.Name),
		)
	}

	// Build issues rows
	var issueRows string
	if len(d.Issues) == 0 {
		issueRows = `<div class="row dim">No active issues</div>`
	}
	for _, issue := range d.Issues {
		sevColor := "#ffaa00"
		if issue.Severity == "critical" {
			sevColor = "#ff4444"
		} else if issue.Severity == "low" {
			sevColor = "#888"
		}
		issueRows += fmt.Sprintf(
			`<div class="row"><span style="color:%s">[%s]</span> <span class="accent">%s</span> %s</div>`,
			sevColor, escapeHTML(issue.Severity), escapeHTML(issue.RepoName), escapeHTML(issue.Summary),
		)
	}

	// Build fixes rows
	var fixRows string
	if len(d.Fixes) == 0 {
		fixRows = `<div class="row dim">No recent fixes</div>`
	}
	for _, fix := range d.Fixes {
		status := `<span style="color:#00ff88">OK</span>`
		if !fix.Success {
			status = `<span style="color:#ff4444">FAIL</span>`
		}
		fixRows += fmt.Sprintf(
			`<div class="row">%s <span class="accent">%s</span> %s</div>`,
			status, escapeHTML(fix.RepoName), escapeHTML(fix.Summary),
		)
	}

	qualityColor := "#00ff88"
	if d.QualityScore < 70 {
		qualityColor = "#ff4444"
	} else if d.QualityScore < 80 {
		qualityColor = "#ffaa00"
	}

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="refresh" content="60">
<title>factory-brain</title>
<style>
*{margin:0;padding:0;box-sizing:border-box}
body{background:#0a0a0f;color:#c0c0c0;font-family:'SF Mono',SFMono-Regular,Consolas,'Liberation Mono',Menlo,monospace;font-size:14px;padding:20px}
h1{color:#00ff88;font-size:22px;margin-bottom:4px}
.subtitle{color:#666;font-size:12px;margin-bottom:24px}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(340px,1fr));gap:16px;margin-bottom:16px}
.card{background:#111118;border:1px solid #1a1a2e;border-radius:8px;padding:16px}
.card h2{color:#00ff88;font-size:14px;text-transform:uppercase;letter-spacing:1px;margin-bottom:12px;border-bottom:1px solid #1a1a2e;padding-bottom:8px}
.comp{padding:4px 0;font-size:13px}
.num-grid{display:grid;grid-template-columns:1fr 1fr;gap:8px}
.num{text-align:center;padding:12px 8px}
.num .val{font-size:28px;font-weight:bold;color:#00ff88}
.num .label{font-size:11px;color:#666;text-transform:uppercase;margin-top:4px}
.num.warn .val{color:#ffaa00}
.num.bad .val{color:#ff4444}
.gauge{text-align:center;padding:16px 0}
.gauge .score{font-size:48px;font-weight:bold}
.gauge .grade{font-size:18px;color:#666;margin-top:4px}
.row{padding:6px 0;border-bottom:1px solid #0e0e16;font-size:13px}
.row:last-child{border-bottom:none}
.accent{color:#00ff88}
.dim{color:#444}
.cost-row{display:flex;justify-content:space-between;padding:8px 0}
.cost-row .amount{color:#00ff88;font-weight:bold}
a{color:#00ff88;text-decoration:none}
a:hover{text-decoration:underline}
.footer{text-align:center;color:#333;font-size:11px;margin-top:24px}
</style>
</head>
<body>
<h1>factory-brain</h1>
<div class="subtitle">autonomous software factory dashboard &mdash; %s</div>

<div class="grid">

<div class="card">
<h2>Pipeline Status</h2>
%s
</div>

<div class="card">
<h2>Today's Numbers</h2>
<div class="num-grid">
<div class="num"><div class="val">%d</div><div class="label">Specs</div></div>
<div class="num"><div class="val">%d</div><div class="label">Builds</div></div>
<div class="num"><div class="val">%d</div><div class="label">Shipped</div></div>
<div class="num %s"><div class="val">%d</div><div class="label">Failed</div></div>
</div>
</div>

<div class="card">
<h2>Quality Score</h2>
<div class="gauge">
<div class="score" style="color:%s">%.1f</div>
<div class="grade">Grade: %s</div>
</div>
</div>

<div class="card">
<h2>Cost Summary</h2>
<div class="cost-row"><span>Today</span><span class="amount">$%.4f</span></div>
<div class="cost-row"><span>Total</span><span class="amount">$%.4f</span></div>
</div>

<div class="card">
<h2>Active Issues</h2>
%s
</div>

<div class="card">
<h2>Recent Fixes (24h)</h2>
%s
</div>

</div>

<div class="footer">factory-brain &mdash; auto-refreshes every 60s &mdash; <a href="/health">/health</a> <a href="/stats">/stats</a> <a href="/report">/report</a></div>

</body>
</html>`,
		escapeHTML(d.Timestamp),
		componentRows,
		d.SpecsToday,
		d.BuildsToday,
		d.Shipped,
		failedClass(d.Failed),
		d.Failed,
		qualityColor,
		d.QualityScore,
		d.QualityGrade,
		d.CostToday,
		d.CostTotal,
		issueRows,
		fixRows,
	)
}

func failedClass(n int) string {
	if n > 0 {
		return "bad"
	}
	return ""
}

func escapeHTML(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, `"`, "&quot;")
	return s
}
