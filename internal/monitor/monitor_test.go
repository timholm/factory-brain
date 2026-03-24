package monitor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/timholm/factory-brain/internal/config"
)

// ---------------------------------------------------------------------------
// Mocks
// ---------------------------------------------------------------------------

// mockCmd records calls and returns canned responses keyed by the first arg.
type mockCmd struct {
	responses map[string]cmdResult
	calls     [][]string
}

type cmdResult struct {
	out string
	err error
}

func (m *mockCmd) Run(name string, args ...string) (string, error) {
	key := name
	if len(args) > 0 {
		key = name + " " + strings.Join(args, " ")
	}
	m.calls = append(m.calls, append([]string{name}, args...))

	// Try exact match first, then prefix match on the first few args.
	if r, ok := m.responses[key]; ok {
		return r.out, r.err
	}
	// Fallback: match by name only.
	if r, ok := m.responses[name]; ok {
		return r.out, r.err
	}
	return "", fmt.Errorf("mock: no response for %q", key)
}

// roundTripFunc adapts a function to http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// mockHTTP returns an HTTPDoer backed by a map of URL -> response.
type mockHTTP struct {
	responses map[string]httpResult
	calls     []string
}

type httpResult struct {
	status int
	body   string
	err    error
}

func (m *mockHTTP) Do(req *http.Request) (*http.Response, error) {
	m.calls = append(m.calls, req.URL.String())
	r, ok := m.responses[req.URL.String()]
	if !ok {
		return nil, fmt.Errorf("mock: no response for %s", req.URL)
	}
	if r.err != nil {
		return nil, r.err
	}
	return &http.Response{
		StatusCode: r.status,
		Body:       io.NopCloser(strings.NewReader(r.body)),
	}, nil
}

// fakeDB satisfies DBQuerier with fully controllable responses.
type fakeDB struct {
	pingErr      error
	scalarValues map[string]scalarResult // keyed by query substring
	execResults  map[string]error        // keyed by query substring
}

type scalarResult struct {
	val interface{}
	err error
}

func (f *fakeDB) PingContext(_ context.Context) error { return f.pingErr }

func (f *fakeDB) QueryScalar(_ context.Context, dest interface{}, query string, _ ...interface{}) error {
	for substr, r := range f.scalarValues {
		if strings.Contains(query, substr) {
			if r.err != nil {
				return r.err
			}
			// Assign the canned value to dest via type switch.
			switch d := dest.(type) {
			case *time.Time:
				if v, ok := r.val.(time.Time); ok {
					*d = v
				}
			case *int64:
				if v, ok := r.val.(int64); ok {
					*d = v
				}
			}
			return nil
		}
	}
	return fmt.Errorf("fakeDB: no scalar response for %q", query)
}

func (f *fakeDB) ExecContext(_ context.Context, query string, _ ...interface{}) (sql.Result, error) {
	for substr, err := range f.execResults {
		if strings.Contains(query, substr) {
			return nil, err
		}
	}
	return nil, nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func testConfig() *config.Config {
	return &config.Config{
		PostgresURL:     "postgres://factory:factory@10.0.0.1:5432/factory?sslmode=disable",
		K8sNamespace:    "factory",
		LLMRouterURL:    "http://10.0.0.1:8444",
		ArchiveServeURL: "http://10.0.0.1:8445",
	}
}

func quietLogger() *log.Logger {
	return log.New(io.Discard, "", 0)
}

func fixedClock(t time.Time) func() time.Time {
	return func() time.Time { return t }
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestHealthyPipeline(t *testing.T) {
	cmd := &mockCmd{responses: map[string]cmdResult{
		// Pods: empty items list = all running
		"kubectl get pods -n factory -o json --field-selector=status.phase!=Running,status.phase!=Succeeded": {
			out: `{"items":[]}`,
		},
		// pg_isready success
		"pg_isready -h 10.0.0.1 -p 5432": {out: "accepting connections"},
		// Disk check
		"kubectl exec -n factory deploy/postgres -- df -h /var/lib/postgresql/data": {
			out: "Filesystem      Size  Used Avail Use% Mounted on\n/dev/sda1       50G   20G   30G  40% /var/lib/postgresql/data",
		},
	}}

	htp := &mockHTTP{responses: map[string]httpResult{
		"http://10.0.0.1:8445/health": {status: 200, body: "ok"},
		"http://10.0.0.1:8444/health": {status: 200, body: "ok"},
	}}

	mon := NewMonitor(testConfig()).
		WithCmd(cmd).
		WithHTTP(htp).
		WithLogger(quietLogger()).
		WithClock(fixedClock(time.Date(2026, 3, 23, 12, 0, 0, 0, time.UTC)))

	// No DB handle → DB-dependent checks (build-queue, etc.) are skipped.
	hc := mon.RunOnce(context.Background())

	if !hc.AllHealthy {
		t.Fatalf("expected all healthy, got issues: %+v", hc.Issues)
	}
	if len(hc.Issues) != 0 {
		t.Fatalf("expected 0 issues, got %d: %+v", len(hc.Issues), hc.Issues)
	}
}

func TestPodNotRunning(t *testing.T) {
	cmd := &mockCmd{responses: map[string]cmdResult{
		"kubectl get pods -n factory -o json --field-selector=status.phase!=Running,status.phase!=Succeeded": {
			out: `{"items":[{"metadata":{"name":"builder-abc"},"status":{"phase":"CrashLoopBackOff"}}]}`,
		},
		"pg_isready -h 10.0.0.1 -p 5432": {out: "accepting connections"},
		"kubectl exec -n factory deploy/postgres -- df -h /var/lib/postgresql/data": {
			out: "Filesystem      Size  Used Avail Use% Mounted on\n/dev/sda1       50G   20G   30G  40% /data",
		},
		"kubectl delete pod -n factory builder-abc": {out: "pod \"builder-abc\" deleted"},
	}}

	htp := &mockHTTP{responses: map[string]httpResult{
		"http://10.0.0.1:8445/health": {status: 200, body: "ok"},
		"http://10.0.0.1:8444/health": {status: 200, body: "ok"},
	}}

	mon := NewMonitor(testConfig()).
		WithCmd(cmd).
		WithHTTP(htp).
		WithLogger(quietLogger())

	hc := mon.RunOnce(context.Background())

	if hc.AllHealthy {
		t.Fatal("expected unhealthy")
	}
	if len(hc.Issues) != 1 {
		t.Fatalf("expected 1 issue, got %d: %+v", len(hc.Issues), hc.Issues)
	}
	iss := hc.Issues[0]
	if iss.Severity != "critical" {
		t.Errorf("expected critical, got %s", iss.Severity)
	}
	if iss.Component != "k8s-pod:builder-abc" {
		t.Errorf("expected component k8s-pod:builder-abc, got %s", iss.Component)
	}
	if !iss.AutoFixable {
		t.Error("expected auto-fixable")
	}

	// Should have attempted a fix.
	if len(hc.FixesApplied) == 0 {
		t.Fatal("expected at least one fix")
	}
	if !hc.FixesApplied[0].Success {
		t.Error("expected fix to succeed")
	}
	if !strings.Contains(hc.FixesApplied[0].Command, "kubectl delete pod") {
		t.Errorf("expected kubectl delete pod command, got %s", hc.FixesApplied[0].Command)
	}
}

func TestArchiveServeDown(t *testing.T) {
	cmd := &mockCmd{responses: map[string]cmdResult{
		"kubectl get pods -n factory -o json --field-selector=status.phase!=Running,status.phase!=Succeeded": {
			out: `{"items":[]}`,
		},
		"pg_isready -h 10.0.0.1 -p 5432":                                            {out: "accepting connections"},
		"kubectl exec -n factory deploy/postgres -- df -h /var/lib/postgresql/data":   {out: "Filesystem Size Used Avail Use% Mounted on\n/dev/sda1 50G 20G 30G 40% /data"},
		"kubectl rollout restart deploy/archive-serve -n factory":                     {out: "deployment.apps/archive-serve restarted"},
	}}

	htp := &mockHTTP{responses: map[string]httpResult{
		"http://10.0.0.1:8445/health": {err: errors.New("connection refused")},
		"http://10.0.0.1:8444/health": {status: 200, body: "ok"},
	}}

	mon := NewMonitor(testConfig()).
		WithCmd(cmd).
		WithHTTP(htp).
		WithLogger(quietLogger())

	hc := mon.RunOnce(context.Background())

	if hc.AllHealthy {
		t.Fatal("expected unhealthy")
	}

	found := false
	for _, iss := range hc.Issues {
		if iss.Component == "archive-serve" {
			found = true
			if iss.Severity != "critical" {
				t.Errorf("expected critical severity, got %s", iss.Severity)
			}
			if !iss.AutoFixable {
				t.Error("expected auto-fixable")
			}
		}
	}
	if !found {
		t.Fatal("expected archive-serve issue")
	}

	// Check the fix was a rollout restart.
	fixFound := false
	for _, fix := range hc.FixesApplied {
		if fix.Issue.Component == "archive-serve" {
			fixFound = true
			if !strings.Contains(fix.Command, "rollout restart") {
				t.Errorf("expected rollout restart command, got %s", fix.Command)
			}
		}
	}
	if !fixFound {
		t.Fatal("expected archive-serve fix")
	}
}

func TestLLMRouterBadStatus(t *testing.T) {
	cmd := &mockCmd{responses: map[string]cmdResult{
		"kubectl get pods -n factory -o json --field-selector=status.phase!=Running,status.phase!=Succeeded": {
			out: `{"items":[]}`,
		},
		"pg_isready -h 10.0.0.1 -p 5432":                                          {out: "accepting connections"},
		"kubectl exec -n factory deploy/postgres -- df -h /var/lib/postgresql/data": {out: "Filesystem Size Used Avail Use% Mounted on\n/dev/sda1 50G 20G 30G 40% /data"},
		"kubectl rollout restart deploy/llm-router -n factory":                      {out: "restarted"},
	}}

	htp := &mockHTTP{responses: map[string]httpResult{
		"http://10.0.0.1:8445/health": {status: 200, body: "ok"},
		"http://10.0.0.1:8444/health": {status: 503, body: "service unavailable"},
	}}

	mon := NewMonitor(testConfig()).
		WithCmd(cmd).
		WithHTTP(htp).
		WithLogger(quietLogger())

	hc := mon.RunOnce(context.Background())

	found := false
	for _, iss := range hc.Issues {
		if iss.Component == "llm-router" {
			found = true
			if !strings.Contains(iss.Message, "503") {
				t.Errorf("expected 503 in message, got %s", iss.Message)
			}
		}
	}
	if !found {
		t.Fatal("expected llm-router issue")
	}
}

func TestPostgresDown(t *testing.T) {
	cmd := &mockCmd{responses: map[string]cmdResult{
		"kubectl get pods -n factory -o json --field-selector=status.phase!=Running,status.phase!=Succeeded": {
			out: `{"items":[]}`,
		},
		"pg_isready -h 10.0.0.1 -p 5432": {out: "no response", err: errors.New("exit status 2")},
		"kubectl exec -n factory deploy/postgres -- df -h /var/lib/postgresql/data": {
			out: "Filesystem Size Used Avail Use% Mounted on\n/dev/sda1 50G 20G 30G 40% /data",
		},
	}}

	htp := &mockHTTP{responses: map[string]httpResult{
		"http://10.0.0.1:8445/health": {status: 200, body: "ok"},
		"http://10.0.0.1:8444/health": {status: 200, body: "ok"},
	}}

	mon := NewMonitor(testConfig()).
		WithCmd(cmd).
		WithHTTP(htp).
		WithLogger(quietLogger())

	hc := mon.RunOnce(context.Background())

	found := false
	for _, iss := range hc.Issues {
		if iss.Component == "postgres" {
			found = true
			if iss.Severity != "critical" {
				t.Errorf("expected critical, got %s", iss.Severity)
			}
		}
	}
	if !found {
		t.Fatal("expected postgres issue")
	}
}

func TestPostgresPingViaDB(t *testing.T) {
	db := &fakeDB{pingErr: errors.New("connection refused")}

	cmd := &mockCmd{responses: map[string]cmdResult{
		"kubectl get pods -n factory -o json --field-selector=status.phase!=Running,status.phase!=Succeeded": {
			out: `{"items":[]}`,
		},
		"kubectl exec -n factory deploy/postgres -- df -h /var/lib/postgresql/data": {
			out: "Filesystem Size Used Avail Use% Mounted on\n/dev/sda1 50G 20G 30G 40% /data",
		},
	}}

	htp := &mockHTTP{responses: map[string]httpResult{
		"http://10.0.0.1:8445/health": {status: 200, body: "ok"},
		"http://10.0.0.1:8444/health": {status: 200, body: "ok"},
	}}

	mon := NewMonitor(testConfig()).
		WithCmd(cmd).
		WithHTTP(htp).
		WithDB(db).
		WithLogger(quietLogger())

	hc := mon.RunOnce(context.Background())

	found := false
	for _, iss := range hc.Issues {
		if iss.Component == "postgres" {
			found = true
			if !strings.Contains(iss.Message, "connection refused") {
				t.Errorf("expected 'connection refused' in message, got %s", iss.Message)
			}
		}
	}
	if !found {
		t.Fatal("expected postgres issue via DB ping")
	}
}

func TestDiskWarning(t *testing.T) {
	cmd := &mockCmd{responses: map[string]cmdResult{
		"kubectl get pods -n factory -o json --field-selector=status.phase!=Running,status.phase!=Succeeded": {
			out: `{"items":[]}`,
		},
		"pg_isready -h 10.0.0.1 -p 5432": {out: "accepting connections"},
		"kubectl exec -n factory deploy/postgres -- df -h /var/lib/postgresql/data": {
			out: "Filesystem      Size  Used Avail Use% Mounted on\n/dev/sda1       50G   40G   10G  80% /var/lib/postgresql/data",
		},
	}}

	htp := &mockHTTP{responses: map[string]httpResult{
		"http://10.0.0.1:8445/health": {status: 200, body: "ok"},
		"http://10.0.0.1:8444/health": {status: 200, body: "ok"},
	}}

	mon := NewMonitor(testConfig()).
		WithCmd(cmd).
		WithHTTP(htp).
		WithLogger(quietLogger())

	hc := mon.RunOnce(context.Background())

	found := false
	for _, iss := range hc.Issues {
		if iss.Component == "postgres-disk" {
			found = true
			if iss.Severity != "warning" {
				t.Errorf("expected warning, got %s", iss.Severity)
			}
			if !strings.Contains(iss.Message, "80%") {
				t.Errorf("expected 80%% in message, got %s", iss.Message)
			}
		}
	}
	if !found {
		t.Fatal("expected disk warning")
	}
}

func TestDiskCritical(t *testing.T) {
	cmd := &mockCmd{responses: map[string]cmdResult{
		"kubectl get pods -n factory -o json --field-selector=status.phase!=Running,status.phase!=Succeeded": {
			out: `{"items":[]}`,
		},
		"pg_isready -h 10.0.0.1 -p 5432": {out: "accepting connections"},
		"kubectl exec -n factory deploy/postgres -- df -h /var/lib/postgresql/data": {
			out: "Filesystem      Size  Used Avail Use% Mounted on\n/dev/sda1       50G   47G   3G  95% /var/lib/postgresql/data",
		},
	}}

	htp := &mockHTTP{responses: map[string]httpResult{
		"http://10.0.0.1:8445/health": {status: 200, body: "ok"},
		"http://10.0.0.1:8444/health": {status: 200, body: "ok"},
	}}

	mon := NewMonitor(testConfig()).
		WithCmd(cmd).
		WithHTTP(htp).
		WithLogger(quietLogger())

	hc := mon.RunOnce(context.Background())

	found := false
	for _, iss := range hc.Issues {
		if iss.Component == "postgres-disk" {
			found = true
			if iss.Severity != "critical" {
				t.Errorf("expected critical, got %s", iss.Severity)
			}
		}
	}
	if !found {
		t.Fatal("expected disk critical issue")
	}
}

func TestAutoFixBuildQueue(t *testing.T) {
	db := &fakeDB{
		execResults: map[string]error{
			"UPDATE builds": nil,
		},
	}

	mon := NewMonitor(testConfig()).
		WithDB(db).
		WithLogger(quietLogger())

	issue := &Issue{
		Severity:    "warning",
		Component:   "build-queue",
		Message:     "no builds shipped",
		AutoFixable: true,
	}

	fix, err := mon.AutoFix(issue)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !fix.Success {
		t.Errorf("expected success, got output: %s", fix.Output)
	}
	if !strings.Contains(fix.Output, "reset stuck builds") {
		t.Errorf("unexpected output: %s", fix.Output)
	}
}

func TestAutoFixIdeaEngine(t *testing.T) {
	cmd := &mockCmd{responses: map[string]cmdResult{
		"kubectl rollout restart deploy/idea-engine -n factory": {out: "restarted"},
	}}

	mon := NewMonitor(testConfig()).
		WithCmd(cmd).
		WithLogger(quietLogger())

	issue := &Issue{
		Severity:    "warning",
		Component:   "idea-engine",
		Message:     "no new candidates",
		AutoFixable: true,
	}

	fix, err := mon.AutoFix(issue)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !fix.Success {
		t.Error("expected success")
	}
	if !strings.Contains(fix.Command, "rollout restart deploy/idea-engine") {
		t.Errorf("expected idea-engine restart command, got %s", fix.Command)
	}
}

func TestAutoFixNotFixable(t *testing.T) {
	mon := NewMonitor(testConfig()).WithLogger(quietLogger())

	issue := &Issue{
		Severity:    "critical",
		Component:   "postgres-disk",
		Message:     "disk at 95%",
		AutoFixable: false,
	}

	fix, err := mon.AutoFix(issue)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fix.Success {
		t.Error("should not succeed for non-fixable issue")
	}
}

func TestAutoFixRetryOnFailure(t *testing.T) {
	// Simulate pod delete failing on first call, succeeding on second.
	callCount := 0
	cmd := &mockCmd{responses: map[string]cmdResult{
		"kubectl get pods -n factory -o json --field-selector=status.phase!=Running,status.phase!=Succeeded": {
			out: `{"items":[{"metadata":{"name":"bad-pod"},"status":{"phase":"Error"}}]}`,
		},
		"pg_isready -h 10.0.0.1 -p 5432":                                          {out: "accepting connections"},
		"kubectl exec -n factory deploy/postgres -- df -h /var/lib/postgresql/data": {out: "Filesystem Size Used Avail Use% Mounted on\n/dev/sda1 50G 20G 30G 40% /data"},
	}}
	// Override Run to track calls for the delete command.
	origRun := cmd.Run
	_ = origRun
	deleteResponses := []cmdResult{
		{out: "", err: errors.New("timeout")},
		{out: "pod deleted", err: nil},
	}
	cmd.responses["kubectl delete pod -n factory bad-pod"] = deleteResponses[0]

	htp := &mockHTTP{responses: map[string]httpResult{
		"http://10.0.0.1:8445/health": {status: 200, body: "ok"},
		"http://10.0.0.1:8444/health": {status: 200, body: "ok"},
	}}

	// We need a custom cmd runner to alternate responses.
	alternatingCmd := &alternatingMockCmd{
		base:         cmd,
		deleteKey:    "kubectl delete pod -n factory bad-pod",
		responses:    deleteResponses,
		currentIndex: 0,
	}

	mon := NewMonitor(testConfig()).
		WithCmd(alternatingCmd).
		WithHTTP(htp).
		WithLogger(quietLogger())

	hc := mon.RunOnce(context.Background())

	_ = callCount

	// Should have 2 fix attempts: first fails, second succeeds.
	podFixes := 0
	var lastFix Fix
	for _, fix := range hc.FixesApplied {
		if strings.HasPrefix(fix.Issue.Component, "k8s-pod:") {
			podFixes++
			lastFix = fix
		}
	}
	if podFixes != 2 {
		t.Fatalf("expected 2 fix attempts, got %d", podFixes)
	}
	if !lastFix.Success {
		t.Error("expected second attempt to succeed")
	}
}

// alternatingMockCmd delegates to base but alternates responses for a specific key.
type alternatingMockCmd struct {
	base         *mockCmd
	deleteKey    string
	responses    []cmdResult
	currentIndex int
}

func (a *alternatingMockCmd) Run(name string, args ...string) (string, error) {
	key := name
	if len(args) > 0 {
		key = name + " " + strings.Join(args, " ")
	}
	if key == a.deleteKey && a.currentIndex < len(a.responses) {
		r := a.responses[a.currentIndex]
		a.currentIndex++
		return r.out, r.err
	}
	return a.base.Run(name, args...)
}

func TestRunLoopCancellation(t *testing.T) {
	cmd := &mockCmd{responses: map[string]cmdResult{
		"kubectl get pods -n factory -o json --field-selector=status.phase!=Running,status.phase!=Succeeded": {out: `{"items":[]}`},
		"pg_isready -h 10.0.0.1 -p 5432":                                          {out: "ok"},
		"kubectl exec -n factory deploy/postgres -- df -h /var/lib/postgresql/data": {out: "Filesystem Size Used Avail Use% Mounted on\n/dev/sda1 50G 20G 30G 40% /data"},
	}}

	htp := &mockHTTP{responses: map[string]httpResult{
		"http://10.0.0.1:8445/health": {status: 200, body: "ok"},
		"http://10.0.0.1:8444/health": {status: 200, body: "ok"},
	}}

	mon := NewMonitor(testConfig()).
		WithCmd(cmd).
		WithHTTP(htp).
		WithLogger(quietLogger())

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		mon.RunLoop(ctx)
		close(done)
	}()

	// Cancel immediately — RunLoop should exit.
	cancel()

	select {
	case <-done:
		// OK
	case <-time.After(5 * time.Second):
		t.Fatal("RunLoop did not exit after context cancellation")
	}
}

func TestExtractHostPort(t *testing.T) {
	tests := []struct {
		url  string
		host string
		port string
	}{
		{"postgres://user:pass@10.0.0.1:5432/db?sslmode=disable", "10.0.0.1", "5432"},
		{"postgres://user:pass@myhost:5433/db", "myhost", "5433"},
		{"postgres://user@host/db", "host", "5432"},
	}
	for _, tt := range tests {
		h := extractHost(tt.url)
		p := extractPort(tt.url)
		if h != tt.host {
			t.Errorf("extractHost(%q) = %q, want %q", tt.url, h, tt.host)
		}
		if p != tt.port {
			t.Errorf("extractPort(%q) = %q, want %q", tt.url, p, tt.port)
		}
	}
}

func TestAutoFixPostgresKillQueries(t *testing.T) {
	db := &fakeDB{
		execResults: map[string]error{
			"pg_terminate_backend": nil,
		},
	}

	mon := NewMonitor(testConfig()).
		WithDB(db).
		WithLogger(quietLogger())

	issue := &Issue{
		Severity:    "critical",
		Component:   "postgres",
		Message:     "overloaded",
		AutoFixable: true,
	}

	fix, err := mon.AutoFix(issue)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !fix.Success {
		t.Errorf("expected success, got: %s", fix.Output)
	}
	if fix.Command != "pg_terminate_backend" {
		t.Errorf("expected pg_terminate_backend command, got %s", fix.Command)
	}
}

func TestMultipleIssues(t *testing.T) {
	cmd := &mockCmd{responses: map[string]cmdResult{
		"kubectl get pods -n factory -o json --field-selector=status.phase!=Running,status.phase!=Succeeded": {
			out: `{"items":[{"metadata":{"name":"worker-1"},"status":{"phase":"Failed"}}]}`,
		},
		"pg_isready -h 10.0.0.1 -p 5432": {out: "", err: errors.New("exit 2")},
		"kubectl exec -n factory deploy/postgres -- df -h /var/lib/postgresql/data": {
			out: "Filesystem Size Used Avail Use% Mounted on\n/dev/sda1 50G 48G 2G 96% /data",
		},
		"kubectl delete pod -n factory worker-1": {out: "deleted"},
	}}

	htp := &mockHTTP{responses: map[string]httpResult{
		"http://10.0.0.1:8445/health": {err: errors.New("refused")},
		"http://10.0.0.1:8444/health": {status: 500, body: "error"},
	}}

	mon := NewMonitor(testConfig()).
		WithCmd(cmd).
		WithHTTP(htp).
		WithLogger(quietLogger())

	hc := mon.RunOnce(context.Background())

	if hc.AllHealthy {
		t.Fatal("expected unhealthy")
	}

	// We expect at least: pod issue, postgres issue, archive-serve issue,
	// llm-router issue, disk issue = 5 issues minimum.
	if len(hc.Issues) < 5 {
		t.Errorf("expected at least 5 issues, got %d: %+v", len(hc.Issues), hc.Issues)
	}

	// Verify components present.
	components := make(map[string]bool)
	for _, iss := range hc.Issues {
		components[iss.Component] = true
	}
	for _, want := range []string{"k8s-pod:worker-1", "postgres", "archive-serve", "llm-router", "postgres-disk"} {
		if !components[want] {
			t.Errorf("missing expected component %s in issues", want)
		}
	}
}

func TestBuildQueueStuck(t *testing.T) {
	now := time.Date(2026, 3, 23, 12, 0, 0, 0, time.UTC)
	staleTime := now.Add(-3 * time.Hour) // 3 hours ago, threshold is 2h

	db := &fakeDB{
		scalarValues: map[string]scalarResult{
			"builds":     {val: staleTime},
			"candidates": {val: now}, // idea-engine is fine
			"embeddings": {val: int64(50)},
		},
		execResults: map[string]error{
			"UPDATE builds": nil,
		},
	}

	cmd := &mockCmd{responses: map[string]cmdResult{
		"kubectl get pods -n factory -o json --field-selector=status.phase!=Running,status.phase!=Succeeded": {out: `{"items":[]}`},
		"pg_isready -h 10.0.0.1 -p 5432":                                          {out: "ok"},
		"kubectl exec -n factory deploy/postgres -- df -h /var/lib/postgresql/data": {out: "Filesystem Size Used Avail Use% Mounted on\n/dev/sda1 50G 20G 30G 40% /data"},
	}}

	htp := &mockHTTP{responses: map[string]httpResult{
		"http://10.0.0.1:8445/health": {status: 200, body: "ok"},
		"http://10.0.0.1:8444/health": {status: 200, body: "ok"},
	}}

	mon := NewMonitor(testConfig()).
		WithCmd(cmd).
		WithHTTP(htp).
		WithDB(db).
		WithClock(fixedClock(now)).
		WithLogger(quietLogger())

	hc := mon.RunOnce(context.Background())

	found := false
	for _, iss := range hc.Issues {
		if iss.Component == "build-queue" {
			found = true
			if iss.Severity != "warning" {
				t.Errorf("expected warning, got %s", iss.Severity)
			}
			if !iss.AutoFixable {
				t.Error("expected auto-fixable")
			}
		}
	}
	if !found {
		t.Fatal("expected build-queue issue")
	}
}

func TestIdeaEngineStuck(t *testing.T) {
	now := time.Date(2026, 3, 23, 12, 0, 0, 0, time.UTC)
	staleTime := now.Add(-7 * time.Hour) // 7 hours ago, threshold is 6h

	db := &fakeDB{
		scalarValues: map[string]scalarResult{
			"builds":     {val: now},        // build queue is fine
			"candidates": {val: staleTime},  // idea-engine is stuck
			"embeddings": {val: int64(100)},
		},
	}

	cmd := &mockCmd{responses: map[string]cmdResult{
		"kubectl get pods -n factory -o json --field-selector=status.phase!=Running,status.phase!=Succeeded": {out: `{"items":[]}`},
		"pg_isready -h 10.0.0.1 -p 5432":                                          {out: "ok"},
		"kubectl exec -n factory deploy/postgres -- df -h /var/lib/postgresql/data": {out: "Filesystem Size Used Avail Use% Mounted on\n/dev/sda1 50G 20G 30G 40% /data"},
		"kubectl rollout restart deploy/idea-engine -n factory":                     {out: "restarted"},
	}}

	htp := &mockHTTP{responses: map[string]httpResult{
		"http://10.0.0.1:8445/health": {status: 200, body: "ok"},
		"http://10.0.0.1:8444/health": {status: 200, body: "ok"},
	}}

	mon := NewMonitor(testConfig()).
		WithCmd(cmd).
		WithHTTP(htp).
		WithDB(db).
		WithClock(fixedClock(now)).
		WithLogger(quietLogger())

	hc := mon.RunOnce(context.Background())

	found := false
	for _, iss := range hc.Issues {
		if iss.Component == "idea-engine" {
			found = true
			if !iss.AutoFixable {
				t.Error("expected auto-fixable")
			}
		}
	}
	if !found {
		t.Fatal("expected idea-engine issue")
	}

	// Verify it attempted a restart.
	fixFound := false
	for _, fix := range hc.FixesApplied {
		if fix.Issue.Component == "idea-engine" && fix.Success {
			fixFound = true
		}
	}
	if !fixFound {
		t.Fatal("expected successful idea-engine fix")
	}
}

func TestEmbeddingsStalled(t *testing.T) {
	now := time.Date(2026, 3, 23, 12, 0, 0, 0, time.UTC)

	db := &fakeDB{
		scalarValues: map[string]scalarResult{
			"builds":     {val: now},
			"candidates": {val: now},
			"embeddings": {val: int64(0)}, // no new embeddings
		},
	}

	cmd := &mockCmd{responses: map[string]cmdResult{
		"kubectl get pods -n factory -o json --field-selector=status.phase!=Running,status.phase!=Succeeded": {out: `{"items":[]}`},
		"pg_isready -h 10.0.0.1 -p 5432":                                          {out: "ok"},
		"kubectl exec -n factory deploy/postgres -- df -h /var/lib/postgresql/data": {out: "Filesystem Size Used Avail Use% Mounted on\n/dev/sda1 50G 20G 30G 40% /data"},
	}}

	htp := &mockHTTP{responses: map[string]httpResult{
		"http://10.0.0.1:8445/health": {status: 200, body: "ok"},
		"http://10.0.0.1:8444/health": {status: 200, body: "ok"},
	}}

	mon := NewMonitor(testConfig()).
		WithCmd(cmd).
		WithHTTP(htp).
		WithDB(db).
		WithClock(fixedClock(now)).
		WithLogger(quietLogger())

	hc := mon.RunOnce(context.Background())

	found := false
	for _, iss := range hc.Issues {
		if iss.Component == "embeddings" {
			found = true
			if iss.Severity != "warning" {
				t.Errorf("expected warning, got %s", iss.Severity)
			}
			if iss.AutoFixable {
				t.Error("embeddings issue should not be auto-fixable")
			}
		}
	}
	if !found {
		t.Fatal("expected embeddings issue")
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("hello world", 5); got != "hello..." {
		t.Errorf("truncate = %q, want %q", got, "hello...")
	}
	if got := truncate("hi", 10); got != "hi" {
		t.Errorf("truncate = %q, want %q", got, "hi")
	}
}
