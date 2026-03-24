package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/timholm/factory-brain/internal/api"
	"github.com/timholm/factory-brain/internal/collector"
	"github.com/timholm/factory-brain/internal/config"
	"github.com/timholm/factory-brain/internal/orchestrator"
)

var version = "dev"

func main() {
	root := &cobra.Command{
		Use:   "factory-brain",
		Short: "Meta-intelligence for claude-code-factory",
		Long:  "Monitors the entire factory pipeline, diagnoses failures, applies fixes, and optimizes throughput.",
	}

	// Global flags
	var dryRun bool
	var verbose bool
	root.PersistentFlags().BoolVar(&dryRun, "dry-run", true, "Preview changes without applying")
	root.PersistentFlags().BoolVar(&verbose, "verbose", false, "Verbose logging")

	// collect
	root.AddCommand(&cobra.Command{
		Use:   "collect",
		Short: "Gather health data from all services",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			c := collector.New(cfg)
			report, err := c.Collect()
			if err != nil {
				return fmt.Errorf("collect: %w", err)
			}

			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(report)
		},
	})

	// diagnose
	root.AddCommand(&cobra.Command{
		Use:   "diagnose",
		Short: "Collect health data and analyze with Claude Opus",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			c := collector.New(cfg)
			report, err := c.Collect()
			if err != nil {
				return fmt.Errorf("collect: %w", err)
			}

			// Print formatted health report
			fmt.Println(report.FormatForLLM())

			if len(report.CollectionErrors) > 0 {
				fmt.Fprintf(os.Stderr, "\n%d collection errors encountered\n", len(report.CollectionErrors))
			}
			return nil
		},
	})

	// fix
	fixCmd := &cobra.Command{
		Use:   "fix",
		Short: "Diagnose and auto-apply fixes (dry-run by default)",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			cfg.DryRun = dryRun

			o := orchestrator.New(cfg)
			result := o.RunCycle()

			if verbose {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(result)
			}

			fmt.Printf("Status: %s\n", result.HealthStatus)
			fmt.Printf("Issues: %d  Fixes: %d/%d  Quality: %.2f\n",
				result.IssuesFound, result.FixesSucceeded, result.FixesApplied, result.QualityScore)
			if result.CostReport != "" {
				fmt.Printf("Cost: %s\n", result.CostReport)
			}
			if len(result.Errors) > 0 {
				fmt.Printf("Errors: %d\n", len(result.Errors))
				for _, e := range result.Errors {
					fmt.Printf("  - %s\n", e)
				}
			}
			return nil
		},
	}
	fixCmd.Flags().BoolVar(&dryRun, "execute", false, "Actually apply fixes (overrides --dry-run)")
	root.AddCommand(fixCmd)

	// improve
	root.AddCommand(&cobra.Command{
		Use:   "improve",
		Short: "Suggest and implement improvements to prompts, configs, pipeline",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			cfg.DryRun = dryRun

			o := orchestrator.New(cfg)
			result := o.RunCycle()

			fmt.Printf("Recommendations (%d):\n", len(result.Recommendations))
			for i, r := range result.Recommendations {
				fmt.Printf("  %d. %s\n", i+1, r)
			}
			return nil
		},
	})

	// report
	root.AddCommand(&cobra.Command{
		Use:   "report",
		Short: "Generate daily status report",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			cfg.DryRun = true // reports are always read-only

			o := orchestrator.New(cfg)
			result := o.RunCycle()

			fmt.Printf("Status: %s\n", result.HealthStatus)
			fmt.Printf("Issues: %d  Fixes: %d/%d  Quality: %.2f\n",
				result.IssuesFound, result.FixesSucceeded, result.FixesApplied, result.QualityScore)
			if len(result.Recommendations) > 0 {
				fmt.Printf("\nRecommendations:\n")
				for i, r := range result.Recommendations {
					fmt.Printf("  %d. %s\n", i+1, r)
				}
			}
			return nil
		},
	})

	// serve
	root.AddCommand(&cobra.Command{
		Use:   "serve",
		Short: "Start HTTP dashboard with live status",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}

			srv := api.New(cfg.ReportsDir, cfg.FactoryDataDir+"/factory.db")

			log.Printf("factory-brain dashboard starting on %s", cfg.ListenAddr)
			return srv.ListenAndServe(cfg.ListenAddr)
		},
	})

	// status
	root.AddCommand(&cobra.Command{
		Use:   "status",
		Short: "Quick one-line health summary",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			c := collector.New(cfg)
			report, err := c.Collect()
			if err != nil {
				return fmt.Errorf("collect: %w", err)
			}

			total := report.BuildsShipped + report.BuildsFailed
			rate := 0.0
			if total > 0 {
				rate = float64(report.BuildsShipped) / float64(total) * 100
			}

			status := "OK"
			for _, p := range report.Pods {
				if p.Status != "Running" {
					status = "DEGRADED"
					break
				}
			}
			if len(report.CollectionErrors) > 0 {
				status = "PARTIAL"
			}

			fmt.Printf("[%s] pods=%d papers=%d specs=%d shipped=%d failed=%d queued=%d rate=%.0f%% cost=$%.4f\n",
				status,
				len(report.Pods),
				report.PaperCount,
				report.SpecCount,
				report.BuildsShipped,
				report.BuildsFailed,
				report.BuildsQueued,
				rate,
				report.RouterCostToday,
			)
			return nil
		},
	})

	// run -- continuous orchestration loop
	root.AddCommand(&cobra.Command{
		Use:   "run",
		Short: "Run continuous orchestration loop (every 6 hours)",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			cfg.DryRun = dryRun

			ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer cancel()

			o := orchestrator.New(cfg)
			o.RunLoop(ctx)
			return nil
		},
	})

	// version
	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print version",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Printf("factory-brain %s\n", version)
		},
	})

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}
