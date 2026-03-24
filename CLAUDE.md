# CLAUDE.md -- Instructions for AI agents working on factory-brain

## What is this?

factory-brain is the meta-intelligence layer for an autonomous software factory. It monitors the full pipeline (archive-serve, idea-engine, factory-line), diagnoses failures, applies fixes via Claude CLI, and optimizes throughput. It is a Go CLI application.

## Project structure

```
factory-brain/
  main.go              Entry point (cobra root command)
  cmd/                  CLI subcommand definitions
  internal/
    config/             Configuration from env vars
    collector/          Gathers health data from K8s, Postgres, SQLite, GitHub, LLM router
    analyzer/           LLM-powered analysis of health reports
    fixer/              Diagnoses and fixes broken builds using Claude CLI
    improver/           Quality improvements to shipped repos
    optimizer/          Resource allocation and cost tuning
    monitor/            Background health monitoring loop
    reporter/           Report generation (JSON, text, Slack)
    api/                HTTP dashboard API server
  deploy/               Kubernetes manifests
  Dockerfile            Multi-stage build
```

## Build and test

```bash
make build          # builds ./factory-brain binary
make test           # runs all tests
make lint           # go vet
make docker         # builds Docker image
```

## Key design decisions

- **Dry-run by default**: All mutating commands (fix, improve, optimize) default to dry-run mode. Pass --execute to apply changes.
- **Non-destructive**: Never deletes repos, never force-pushes, never drops data. All fixes go through branches and PRs.
- **Partial failure tolerance**: The collector captures per-source errors without aborting. A failed K8s call does not prevent Postgres stats from being collected.
- **Config from env vars**: All config comes from environment variables with sensible defaults. See internal/config/config.go.

## Conventions

- Go 1.22, standard library preferred over external deps
- cobra for CLI, lib/pq for Postgres
- Structured logging to stderr, data output to stdout
- All times in UTC
- Error wrapping with fmt.Errorf("context: %w", err)

## What NOT to do

- Do not add a web frontend -- this is a backend/CLI tool with a JSON API
- Do not add ORM layers -- raw SQL with lib/pq is intentional
- Do not change dry-run defaults -- safety first
- Do not add dependencies without strong justification
