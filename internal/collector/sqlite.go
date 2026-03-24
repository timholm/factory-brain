package collector

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"time"
)

// BuildStats holds aggregate build pipeline stats from the factory SQLite DB.
type BuildStats struct {
	Shipped      int
	Failed       int
	Queued       int
	RecentErrors []BuildError
}

// SQLiteCollector queries the factory SQLite database for build stats.
type SQLiteCollector struct {
	dataDir string
}

// NewSQLiteCollector creates a collector for the factory data directory.
func NewSQLiteCollector(dataDir string) *SQLiteCollector {
	return &SQLiteCollector{dataDir: dataDir}
}

// GetBuildStats returns build pipeline statistics from the factory DB.
func (s *SQLiteCollector) GetBuildStats() (*BuildStats, error) {
	dbPath := filepath.Join(s.dataDir, "factory.db")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", dbPath, err)
	}
	defer db.Close()

	stats := &BuildStats{}

	// Count by status
	_ = db.QueryRow("SELECT COUNT(*) FROM builds WHERE status = 'shipped'").Scan(&stats.Shipped)
	_ = db.QueryRow("SELECT COUNT(*) FROM builds WHERE status = 'failed'").Scan(&stats.Failed)
	_ = db.QueryRow("SELECT COUNT(*) FROM builds WHERE status IN ('queued', 'building')").Scan(&stats.Queued)

	// Recent errors (last 10 failed builds)
	rows, err := db.Query(`
		SELECT id, COALESCE(repo_name, ''), COALESCE(stage, ''), COALESCE(error_log, ''), created_at
		FROM builds
		WHERE status = 'failed'
		ORDER BY created_at DESC
		LIMIT 10
	`)
	if err != nil {
		return stats, nil // Return partial stats
	}
	defer rows.Close()

	for rows.Next() {
		var e BuildError
		var createdAt string
		if err := rows.Scan(&e.ID, &e.RepoName, &e.Stage, &e.ErrorLog, &createdAt); err != nil {
			continue
		}
		e.CreatedAt, _ = time.Parse(time.RFC3339, createdAt)
		stats.RecentErrors = append(stats.RecentErrors, e)
	}

	return stats, nil
}
