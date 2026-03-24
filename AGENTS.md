# AGENTS.md -- Multi-agent coordination for factory-brain

## Overview

factory-brain is designed to be operated by AI agents as part of the Claude Code Factory pipeline. This file describes how agents should interact with factory-brain.

## Agent roles

### Factory Orchestrator
- Runs `factory-brain collect` and `factory-brain analyze` to understand pipeline health
- Decides which fix/improve/optimize actions to trigger
- Reviews dry-run output before approving --execute runs

### Build Fixer
- Called by factory-brain when a build failure is detected
- Receives the error log and repo context
- Uses Claude CLI to diagnose and fix the issue on a branch
- Creates a PR for human or orchestrator review

### Quality Improver
- Runs after a repo is shipped to GitHub
- Evaluates code quality, test coverage, documentation
- Creates improvement PRs on shipped repos

### Resource Optimizer
- Monitors K8s resource usage and LLM router costs
- Recommends scaling changes and model routing adjustments

## API for agents

Agents should interact with factory-brain via:

1. **CLI** (preferred for scripts and cron):
   ```bash
   factory-brain fix --dry-run
   factory-brain collect | jq .
   ```

2. **HTTP API** (for real-time integration):
   ```bash
   curl http://factory-brain:8090/api/status
   curl -X POST http://factory-brain:8090/api/fix
   ```

## Safety rules for agents

1. Always start with `--dry-run` and inspect the output
2. Never delete repositories or drop database tables
3. All fixes must go through git branches, never commit directly to main
4. Log every action with timestamp and rationale
5. If unsure, collect more data before acting

## Context files agents should read

- `CLAUDE.md` -- project conventions and build instructions
- `internal/config/config.go` -- all environment variables and defaults
- `internal/collector/collector.go` -- the health data model
