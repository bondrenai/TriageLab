package investigation

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bondrenai/TriageLab/internal/casefile"
	"github.com/bondrenai/TriageLab/internal/corpus"
	"github.com/bondrenai/TriageLab/internal/kagent"
	"github.com/bondrenai/TriageLab/internal/report"
)

// The corpus is examples/corpus.json plus, when present, the real upstream
// issues in examples/oss/manifest.json. Their snapshots are checked out on
// demand; a case without one is a miss that names the fix.
var (
	corpusManifestPath   = filepath.Join("..", "..", "examples", "corpus.json")
	upstreamManifestPath = filepath.Join("..", "..", "examples", "oss", "manifest.json")
	// corpusCleanupReserve keeps time after a case's run context ends for
	// the run's own bounded cleanup and the scorecard, before go test's
	// -timeout panics.
	corpusCleanupReserve = 2 * time.Minute
	// corpusMinimumCaseTime is the least run time worth spending tokens on.
	corpusMinimumCaseTime = time.Minute
)

// TestLiveInvestigation scores the evaluation corpus against a real
// deployment. It never falls back to a mock. Opt-in requires a dedicated real
// kagent/Substrate deployment and a working model credential in its gateway.
// Every case costs model tokens: TRIAGELAB_CASES=name,name selects a subset,
// authored or oss selects a track, and all runs both. The default is
// config-bug. The test fails at the end if any selected case missed.
func TestLiveInvestigation(t *testing.T) {
	if os.Getenv("TRIAGELAB_INTEGRATION") != "1" {
		t.Skip("set TRIAGELAB_INTEGRATION=1 for real kagent/Substrate/model integration")
	}
	paths := []string{corpusManifestPath}
	if _, err := os.Stat(upstreamManifestPath); err == nil {
		paths = append(paths, upstreamManifestPath)
	}
	loaded, err := corpus.Load(paths...)
	if err != nil {
		t.Fatal(err)
	}
	cases, err := loaded.Select(os.Getenv("TRIAGELAB_CASES"))
	if err != nil {
		t.Fatalf("TRIAGELAB_CASES: %v", err)
	}
	configPath := os.Getenv("TRIAGELAB_CONFIG")
	if configPath != "" && !filepath.IsAbs(configPath) {
		configPath = filepath.Join("..", "..", configPath)
	}
	config, err := LoadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	token := os.Getenv(config.TokenEnv)
	if token == "" {
		t.Fatal("live integration requires a caller token")
	}
	client, err := kagent.New(config.Endpoint, config.UserID, token, time.Duration(config.RequestTimeout)*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	// Reports and the scorecard are kept only when TRIAGELAB_REPORT_DIR is set.
	// A relative directory is resolved from the repository root, like TRIAGELAB_CONFIG.
	root := os.Getenv("TRIAGELAB_REPORT_DIR")
	if root == "" {
		root = t.TempDir()
	} else if !filepath.IsAbs(root) {
		root = filepath.Join("..", "..", root)
	}
	if root, err = filepath.Abs(root); err != nil {
		t.Fatal(err)
	}
	scores := make([]corpus.Score, 0, len(cases))
	for _, entry := range cases {
		t.Run(entry.Name, func(t *testing.T) {
			score := corpus.Score{Case: entry.Name, Source: entry.Provenance(), Expected: entry.Outcomes, Status: "miss", Misses: []string{}}
			defer func() {
				if len(score.Misses) > 0 {
					where := score.Report
					if where == "" {
						where = "not written"
					}
					t.Errorf("%s %s (report %s):\n- %s", entry.Name, score.Status, where, strings.Join(score.Misses, "\n- "))
				}
				scores = append(scores, score)
			}()
			ctx := context.Background()
			if deadline, ok := t.Deadline(); ok {
				stop := deadline.Add(-corpusCleanupReserve)
				if time.Until(stop) < corpusMinimumCaseTime {
					score.Status = "not_run"
					score.Misses = append(score.Misses, "go test deadline too close to start; raise -timeout or select fewer cases")
					return
				}
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, stop)
				defer cancel()
			}
			if ready, problems, err := entry.CheckedOut(); err != nil {
				score.Misses = append(score.Misses, err.Error())
				return
			} else if !ready {
				score.Misses = append(score.Misses, "ingest: "+strings.Join(problems, "; ")+"; run make corpus-checkout")
				return
			}
			fixture, err := filepath.Abs(entry.Dir)
			if err != nil {
				score.Misses = append(score.Misses, err.Error())
				return
			}
			description, err := os.ReadFile(filepath.Join(fixture, "issue.md"))
			if err != nil {
				score.Misses = append(score.Misses, err.Error())
				return
			}
			c, err := casefile.Ingest(string(description), fixture, nil, nil)
			if err != nil {
				score.Misses = append(score.Misses, "ingest: "+err.Error())
				return
			}
			// The directory name would give away an upstream case's issue
			// number and evaluation point.
			c.Environment["repository_name"] = entry.RepositoryName()
			dir := filepath.Join(root, c.ID)
			score.Report = filepath.Join(dir, "report.json")
			investigator := Investigator{Client: client, Config: config, Secrets: []string{token}, Progress: func(s string) { t.Log(s) }}
			started := time.Now()
			result, runErr := investigator.Run(ctx, c, dir)
			score.DurationSeconds = math.Round(time.Since(started).Seconds()*10) / 10
			canonical, err := corpus.Canonical(result)
			if result != nil && (result.Status == StatusPaused || result.Status == StatusPausing) {
				// Evaluations have no operator to resume them. Score the saved
				// round, then release the resources using the private journal.
				closeCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
				closed, closeErr := investigator.Close(closeCtx, dir)
				cancel()
				runErr = errors.Join(runErr, closeErr)
				if closed != nil && closed.Cleanup != nil && canonical != nil {
					canonical["cleanup"] = map[string]any{
						"sandbox_deleted": closed.Cleanup.SandboxDeleted,
						"session_deleted": closed.Cleanup.SessionDeleted,
					}
				}
			}
			if err != nil {
				score.Misses = append(score.Misses, "encode report: "+err.Error())
				return
			}
			score.Outcome = corpus.String(canonical["outcome"])
			score.RunStatus = corpus.String(canonical["status"])
			score.Experiments = len(corpus.List(canonical["experiments"]))
			for _, miss := range corpus.ScoreReport(entry, canonical, runErr) {
				miss, _ = report.Redacted(miss, token)
				score.Misses = append(score.Misses, miss)
			}
			if len(score.Misses) == 0 {
				score.Status = "pass"
				t.Logf("pass: real investigator, sandbox evidence and cleanup matched expectations; report %s", score.Report)
			}
		})
	}
	// Optional caller-supplied label; kagent 1.0.0 does not expose model name or token usage on the wire.
	model := strings.TrimSpace(os.Getenv("TRIAGELAB_MODEL"))
	card := corpus.Scorecard{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339), Commit: corpus.BuildCommit(),
		Agent: config.Agent, Model: model, Template: config.Template,
		KAgent: kagent.Version, Total: len(scores), Cases: scores,
	}
	for _, score := range scores {
		switch score.Status {
		case "pass":
			card.Passed++
		case "not_run":
			card.NotRun++
		}
	}
	t.Logf("corpus scorecard: %d of %d passed, %d not run\n%s", card.Passed, card.Total, card.NotRun, corpus.Table(scores))
	path, err := corpus.WriteScorecard(root, card, token)
	if err != nil {
		t.Errorf("write scorecard: %v", err)
	} else {
		t.Logf("scorecard: %s", path)
	}
	if card.Passed != card.Total {
		t.Errorf("%d of %d corpus cases missed", card.Total-card.Passed, card.Total)
	}
}
