package collector

import (
	"database/sql"
	"fmt"
	"time"

	_ "github.com/lib/pq"
)

// PostgresStats holds aggregate stats from the factory Postgres database.
type PostgresStats struct {
	PaperCount      int
	EmbeddingCount  int
	CandidateCount  int
	SpecCount       int
	SpecsToday      int
	SpecsThisWeek   int
	AvgSpecScore    float64
	LastSyncTime    time.Time
	PaperGrowthRate float64
}

// PostgresCollector queries the factory Postgres database.
type PostgresCollector struct {
	dsn string
}

// NewPostgresCollector creates a collector for the given DSN.
func NewPostgresCollector(dsn string) *PostgresCollector {
	return &PostgresCollector{dsn: dsn}
}

// GetStats queries all relevant tables and returns aggregate stats.
func (p *PostgresCollector) GetStats() (*PostgresStats, error) {
	db, err := sql.Open("postgres", p.dsn)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	defer db.Close()

	db.SetConnMaxLifetime(10 * time.Second)
	db.SetMaxOpenConns(2)

	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	stats := &PostgresStats{}

	// Paper count
	_ = db.QueryRow("SELECT COUNT(*) FROM papers").Scan(&stats.PaperCount)

	// Embedding count
	_ = db.QueryRow("SELECT COUNT(*) FROM embeddings").Scan(&stats.EmbeddingCount)

	// Candidate count
	_ = db.QueryRow("SELECT COUNT(*) FROM candidates").Scan(&stats.CandidateCount)

	// Spec count
	_ = db.QueryRow("SELECT COUNT(*) FROM specs").Scan(&stats.SpecCount)

	// Specs today
	_ = db.QueryRow("SELECT COUNT(*) FROM specs WHERE created_at >= CURRENT_DATE").Scan(&stats.SpecsToday)

	// Specs this week
	_ = db.QueryRow("SELECT COUNT(*) FROM specs WHERE created_at >= CURRENT_DATE - INTERVAL '7 days'").Scan(&stats.SpecsThisWeek)

	// Average spec score
	_ = db.QueryRow("SELECT COALESCE(AVG(score), 0) FROM specs WHERE score IS NOT NULL").Scan(&stats.AvgSpecScore)

	// Last sync time (most recent paper)
	var lastSync sql.NullTime
	_ = db.QueryRow("SELECT MAX(created_at) FROM papers").Scan(&lastSync)
	if lastSync.Valid {
		stats.LastSyncTime = lastSync.Time
	}

	// Paper growth rate: papers added in last 7 days / 7
	var recentPapers int
	_ = db.QueryRow("SELECT COUNT(*) FROM papers WHERE created_at >= CURRENT_DATE - INTERVAL '7 days'").Scan(&recentPapers)
	stats.PaperGrowthRate = float64(recentPapers) / 7.0

	return stats, nil
}

// ExecSQL executes an arbitrary SQL statement (for fixes).
func (p *PostgresCollector) ExecSQL(query string) error {
	db, err := sql.Open("postgres", p.dsn)
	if err != nil {
		return fmt.Errorf("connect postgres: %w", err)
	}
	defer db.Close()

	_, err = db.Exec(query)
	if err != nil {
		return fmt.Errorf("exec sql: %w", err)
	}
	return nil
}
