# factory-brain

Meta-intelligence layer for the Claude Code Factory autonomous software pipeline.

factory-brain monitors every service in the factory stack, diagnoses failures, applies fixes via Claude CLI, optimizes throughput, and exposes a real-time dashboard API. It is the self-healing nervous system that turns a collection of loosely coupled services into a reliable autonomous software factory.

## Architecture

```
                        +-------------------+
                        |   factory-brain   |
                        |  (this service)   |
                        +--------+----------+
                                 |
          +----------+-----------+-----------+----------+
          |          |           |           |          |
     collect     analyze       fix       optimize   report
          |          |           |           |          |
  +-------+--+  +---+---+  +---+---+  +----+---+  +---+---+
  | K8s pods | |  LLM   | | Claude | | Resource | | JSON  |
  | Postgres | | router | |  CLI   | |  tuning  | | HTML  |
  | SQLite   | | health | | git    | | scaling  | | Slack |
  | GitHub   | | scores | | fixes  | | costs    | |       |
  +----------+ +--------+ +--------+ +---------+ +-------+
       ^            ^           |           |
       |            |           v           v
  +---------+  +--------+  +--------+  +--------+
  | archive | | idea-  |  | GitHub | | K8s    |
  | -serve  | | engine |  | repos  | | deploy |
  +---------+ +--------+  +--------+ +--------+
```

## CLI Commands

```
factory-brain collect      Gather health data from all services (K8s, Postgres, GitHub, LLM router)
factory-brain analyze      Run LLM analysis on collected health report, produce actionable insights
factory-brain fix          Diagnose and fix broken builds/pods using Claude CLI (dry-run by default)
factory-brain improve      Identify and apply quality improvements to shipped repos
factory-brain optimize     Tune resource allocations, scaling, and cost across the pipeline
factory-brain report       Generate daily/weekly reports (JSON, human-readable, Slack-ready)
factory-brain serve        Start the dashboard API server (default :9090)
factory-brain status       Quick one-line health summary
factory-brain version      Print version
```

### Global Flags

```
--dry-run       Preview changes without applying (default: true for fix/improve/optimize)
--verbose       Verbose logging
--config        Path to config file (default: env vars)
```

## Environment Variables

| Variable            | Default                                         | Description                              |
|---------------------|--------------------------------------------------|------------------------------------------|
| `POSTGRES_URL`      | `postgres://factory:factory@100.64.199.73:5432/factory?sslmode=disable` | Factory database connection |
| `FACTORY_DATA_DIR`  | `/srv/factory`                                   | Root data directory                      |
| `FACTORY_GIT_DIR`   | `/srv/factory/git`                               | Cloned repo working directory            |
| `GITHUB_TOKEN`      | (required)                                       | GitHub personal access token             |
| `GITHUB_USER`       | `timholm`                                        | GitHub username for API calls            |
| `CLAUDE_BINARY`     | `claude`                                         | Path to Claude CLI binary                |
| `K8S_NAMESPACE`     | `factory`                                        | Kubernetes namespace to monitor          |
| `LLM_ROUTER_URL`    | `http://100.64.199.73:8444`                      | LLM router API endpoint                  |
| `ARCHIVE_SERVE_URL` | `http://100.64.199.73:8445`                      | Archive serve API endpoint               |
| `REPORTS_DIR`       | `/srv/factory/reports`                           | Report output directory                  |
| `LISTEN_ADDR`       | `:9090`                                          | Dashboard API listen address             |
| `DRY_RUN`           | `true`                                           | Global dry-run default                   |

## Safety Guarantees

factory-brain is designed to be non-destructive by default:

- **Dry-run by default**: `fix`, `improve`, and `optimize` commands preview changes without applying them. Pass `--execute` to apply.
- **No repo deletion**: factory-brain never deletes repositories. It only creates branches, commits, and pull requests.
- **Audit logging**: Every action (including dry-run previews) is logged to `REPORTS_DIR` with timestamps.
- **Scoped K8s RBAC**: The service account can only get/list/watch/delete pods, get/list deployments, and get/list services -- within the `factory` namespace only.
- **Pod deletion only for restarts**: The only destructive K8s action is deleting crashed pods to trigger restarts.

## Pipeline Integration

factory-brain sits on top of the full factory pipeline:

1. **archive-serve** scrapes arxiv papers into Postgres
2. **idea-engine** generates software specs from research papers
3. **factory-line** builds repos from specs using Claude CLI
4. **factory-brain** (this) monitors everything, fixes failures, improves quality

The typical flow:
```
archive-serve --> idea-engine --> factory-line --> GitHub
       ^                                           |
       |              factory-brain                 |
       +------- monitors + fixes + improves -------+
```

## Dashboard API Endpoints

The `serve` command starts an HTTP API:

| Method | Path              | Description                                    |
|--------|-------------------|------------------------------------------------|
| GET    | `/`               | HTML dashboard (auto-refreshes every 60s)      |
| GET    | `/health`         | Liveness/readiness probe with component checks  |
| GET    | `/report`         | Latest daily report (markdown content as JSON)  |
| GET    | `/reports`        | List all report files with dates and sizes      |
| GET    | `/issues`         | Active issues (open/investigating)              |
| GET    | `/fixes`          | Recent fixes applied in the last 24 hours       |
| GET    | `/stats`          | Aggregate metrics (ship rate, quality, costs)   |
| GET    | `/quality`        | Per-repo quality scores and grades              |
| GET    | `/costs`          | Cost breakdown by category                      |

## Kubernetes Deployment

### Prerequisites

- Kubernetes cluster with the `factory` namespace
- `ghcr-login` imagePullSecret for pulling from GHCR
- Secrets: `factory-brain-secrets` (postgres-url, github-token) and `claude-credentials` (credentials.json)
- PVC: `factory-data` for persistent storage

### Deploy

```bash
# Create secrets (copy and edit the example first)
cp deploy/secrets.yaml.example deploy/secrets.yaml
# Edit deploy/secrets.yaml with real values
kubectl apply -f deploy/secrets.yaml

# Deploy RBAC, service, and deployment
kubectl apply -f deploy/rbac.yaml
kubectl apply -f deploy/service.yaml
kubectl apply -f deploy/deployment.yaml

# Verify
kubectl -n factory get pods -l app=factory-brain
kubectl -n factory logs -l app=factory-brain -c brain --tail=50
```

### Architecture in K8s

The deployment runs two containers:

- **brain**: Runs `factory-brain fix --dry-run` in a loop every 6 hours. Collects health data, analyzes it, and applies fixes.
- **monitor**: Runs `factory-brain serve` on port 8090, exposed via NodePort 30090. Provides the dashboard API.

An init container copies Claude CLI credentials from a Kubernetes secret into a shared emptyDir volume.

### Access the Dashboard

```bash
# Via NodePort (from any node)
curl http://<node-ip>:30090/api/status

# Via port-forward (from your machine)
kubectl -n factory port-forward svc/factory-brain 8090:8090
curl http://localhost:8090/api/status
```

## Build

```bash
# Local
make build
./factory-brain status

# Docker
make docker
# or
docker build --build-arg VERSION=$(git describe --tags --always) -t factory-brain .

# Run locally
export POSTGRES_URL="postgres://factory:factory@100.64.199.73:5432/factory?sslmode=disable"
export GITHUB_TOKEN="ghp_..."
./factory-brain collect
./factory-brain analyze
./factory-brain fix --dry-run
```

## License

MIT -- see [LICENSE](LICENSE).
