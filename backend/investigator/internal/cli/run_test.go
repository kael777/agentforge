package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/audit"
	"github.com/kael777/agentforge/backend/investigator/internal/cli"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/policy"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func app(dir string) cli.App {
	return cli.App{Reader: source.Fixture{}, History: audit.NewJSONL(dir)}
}

type output[T any] struct {
	Version                int `json:"schema_version"`
	Target, Source, Status string
	ObservedAt             *string `json:"observed_at"`
	Data                   T
	Error                  *struct{ Code string }
}

func run[T any](t *testing.T, a cli.App, code int, command string) output[T] {
	t.Helper()
	var stdout, stderr bytes.Buffer
	got := a.Run(t.Context(), strings.Fields(command), &stdout, &stderr)
	if got != code || stderr.Len() != 0 {
		t.Fatalf("%s exit %d, stdout %s stderr %s", command, got, stdout.String(), stderr.String())
	}
	var out output[T]
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || out.Version != 1 {
		t.Fatalf("%s JSON: %s, %v", command, stdout.String(), err)
	}
	return out
}

func TestStatusJSON(t *testing.T) {
	a := app(t.TempDir())
	s := run[ops.Status](t, a, 0, "status --json demo/shop")
	if s.Status != "completed" || s.Error != nil || s.Target != "demo/shop" || s.Source != "fixture" || s.ObservedAt == nil || *s.ObservedAt != "2026-12-26T10:15:00Z" || s.Data.Health != "degraded" || s.Data.Services["api"].Ready != 2 || s.Data.Gateways.Expected != 2 {
		t.Fatalf("shop %+v", s)
	}
	b := run[ops.Status](t, a, 0, "status --json demo/blog")
	if b.Data.Health != "healthy" || b.Data.Gateways.Expected != 1 || len(b.Data.Services) != 2 {
		t.Fatalf("blog %+v", b)
	}
}

func TestInventoryAndSelection(t *testing.T) {
	a := app(t.TempDir())
	topo := run[source.Topology](t, a, 0, "inventory --json demo/blog")
	if topo.ObservedAt != nil || topo.Data.Application.ID != "blog" || len(topo.Data.Gateways) != 1 || topo.Data.Domain != "blog.example.test" || len(topo.Data.Routes) != 4 {
		t.Fatalf("inventory %+v", topo)
	}
	s := run[ops.Status](t, a, 0, "check --json --service api demo/shop")
	api := s.Data.Services["api"]
	if s.Data.Gateways != nil || len(s.Data.Services) != 1 || len(api.Instances) != 3 || api.Instances[1].Result.State != "not_ready" || api.NotReadyIDs[0] != "api-02" {
		t.Fatalf("check %+v", s)
	}
	one := run[ops.Status](t, a, 0, "status --service api --instance api-02 --json demo/shop")
	api = one.Data.Services["api"]
	if one.Data.Health != "unhealthy" || one.Data.Gateways != nil || api.ReadinessSummary != nil || len(api.Instances) != 1 || api.Instances[0].InstanceID != "api-02" {
		t.Fatalf("instance %+v", one)
	}
}

type counted struct {
	source.Fixture
	loads int
}

func (r *counted) Load(ctx context.Context, t ops.Target) (source.Site, error) {
	r.loads++
	s, err := r.Fixture.Load(ctx, t)
	if err == nil {
		delete(s.States["api"], "api-03")
	}
	return s, err
}

func TestRejectBeforeRead(t *testing.T) {
	dir := t.TempDir()
	reader := &counted{}
	a := app(dir)
	a.Reader = reader
	for _, cmd := range []string{
		"status --json", "status --json demo", "status demo/shop --json", "status --instance api-01 --json demo/shop",
		"status --service api --service ws --json demo/shop", "status --service= --json demo/shop",
		"check --json --url https://secret demo/shop", "inventory --json demo/../shop",
		"drain --record --service api --instance api-01 --json demo/shop",
		"drain --dry-run=false --json --instance api-01 --service api demo/shop",
		"drain --dry-run --service api --json demo/shop", "audit --actor human --json demo/shop",
		"replay --json demo/shop", "replay --json --id ../file demo/shop", "deploy --json demo/shop",
	} {
		out := run[any](t, a, 2, cmd)
		if out.Error == nil || out.Error.Code != "invalid_arguments" || out.Status != "failed" || out.Data != nil {
			t.Fatalf("invalid %s: %+v", cmd, out)
		}
	}
	for _, cmd := range []string{"status --json prod/shop", "check --json demo/other", "audit --json lab/shop", "replay --id run-01 --json prod/shop"} {
		out := run[any](t, a, 1, cmd)
		if out.Error == nil || out.Error.Code != "target_unavailable" {
			t.Fatalf("unauthorized %s: %+v", cmd, out)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var buf bytes.Buffer
	if code := a.Run(ctx, []string{"status", "--json", "demo/shop"}, &buf, &buf); code != 130 || !json.Valid(buf.Bytes()) {
		t.Fatalf("cancel %d %s", code, buf.String())
	}
	if files, _ := os.ReadDir(dir); len(files) > 0 || reader.loads != 0 {
		t.Fatal("invalid command read data or created files")
	}
}

func TestPartialStatus(t *testing.T) {
	a := app(t.TempDir())
	a.Reader = &counted{}
	s := run[ops.Status](t, a, 3, "status --json demo/shop")
	if s.Status != "partial" || s.Data.Health != "unknown" || s.Data.Services["api"].Observed != 2 {
		t.Fatalf("partial %+v", s)
	}
}

func TestDryRunMissingEvidence(t *testing.T) {
	a := app(t.TempDir())
	a.Reader = &counted{}
	p := run[preview](t, a, 3, "drain --dry-run --service api --instance api-01 --json demo/shop")
	if p.Status != "partial" || p.Data.Report.Final.Decision != "deny" || p.Data.Report.Final.Reason != "incomplete_observations" {
		t.Fatalf("缺测时应保留拒绝结论并标 partial %+v", p)
	}
}

func TestLocalAuditErrors(t *testing.T) {
	dir := t.TempDir()
	a := app(dir)
	p := run[preview](t, a, 0, "drain --dry-run --service api --instance api-01 --record --json demo/shop")
	path := filepath.Join(dir, "events.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	modified := bytes.ReplaceAll(data, []byte("below_min_ready"), []byte("changed"))
	if err := os.WriteFile(path, modified, 0600); err != nil {
		t.Fatal(err)
	}
	diff := run[audit.ReplayResult](t, a, 1, "replay --json --id "+p.Data.ID+" demo/shop")
	if diff.Error == nil || diff.Error.Code != "replay_mismatch" || diff.Data.Match || diff.Data.Recomputed.Final.Reason != "below_min_ready" {
		t.Fatalf("mismatch %+v", diff)
	}
	if err := os.WriteFile(path, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	failed := run[any](t, a, 1, "drain --dry-run --service api --instance api-02 --record --json demo/shop")
	if failed.Data != nil || failed.Error == nil || failed.Error.Code != "audit_unavailable" {
		t.Fatalf("保存失败不能继续返回策略结果 %+v", failed)
	}
	a.History = nil
	run[ops.Status](t, a, 0, "status --json demo/shop")
	run[any](t, a, 1, "audit --json demo/shop")
}

type preview struct {
	DryRun bool `json:"dry_run"`
	ID     string
	Report policy.EvaluationReport
}

func TestPreviewAndHistory(t *testing.T) {
	dir := t.TempDir()
	a := app(dir)
	const drain = "drain --json --dry-run --service api --instance "
	for _, cmd := range []string{"status --json --service catalog demo/blog", drain + "api-99 --record demo/shop"} {
		out := run[any](t, a, 1, cmd)
		if out.Error == nil || out.Error.Code != "selection_unavailable" {
			t.Fatalf("missing %s: %+v", cmd, out)
		}
	}
	x := run[preview](t, a, 0, drain+"api-02 demo/shop")
	if !x.Data.DryRun || x.Data.ID != "" || x.Data.Report.Final.Decision != "require_approval" {
		t.Fatalf("dry run %+v", x)
	}
	empty := run[[]audit.Summary](t, a, 0, "audit --json demo/shop")
	if files, _ := os.ReadDir(dir); len(files) > 0 || empty.Data == nil || len(empty.Data) > 0 {
		t.Fatal("unexpected local write")
	}
	p := run[preview](t, a, 0, drain+"api-01 --record demo/shop")
	if !p.Data.DryRun || p.Data.ID == "" || p.Data.Report.Final.Decision != "deny" || p.Data.Report.Final.Reason != "below_min_ready" || p.Data.Report.Results[1].Status != "skipped" {
		t.Fatalf("record %+v", p)
	}
	path := filepath.Join(dir, "events.jsonl")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	reader := &counted{}
	b := app(dir)
	b.Reader = reader
	list := run[[]audit.Summary](t, b, 0, "audit --json demo/shop")
	id := p.Data.ID
	if len(list.Data) != 1 || list.Data[0].ID != id || list.Source != "audit" {
		t.Fatalf("list %+v", list)
	}
	other := run[[]audit.Summary](t, b, 0, "audit --json demo/blog")
	if len(other.Data) != 0 {
		t.Fatalf("cross app %+v", other)
	}
	miss := run[any](t, b, 1, "replay --json --id "+id+" demo/blog")
	if miss.Error == nil || miss.Error.Code != "audit_not_found" {
		t.Fatalf("wrong scope %+v", miss)
	}
	match := run[audit.ReplayResult](t, b, 0, "replay --json --id "+id+" demo/shop")
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) || reader.loads != 0 || !match.Data.Match || match.Data.Recomputed.Final.Decision != "deny" {
		t.Fatalf("replay %+v %v", match, err)
	}
}

func TestTextAndErrors(t *testing.T) {
	a := app(t.TempDir())
	for _, tc := range []struct{ cmd, expected string }{
		{"--help", "--dry-run"}, {"drain --help", "--dry-run"}, {"inventory demo/shop", "15555"}, {"status demo/shop", "degraded"},
		{"check --service api demo/shop", "api-02"}, {"drain --dry-run --service api --instance api-01 demo/shop", "below_min_ready"},
	} {
		var out, diag bytes.Buffer
		if code := a.Run(t.Context(), strings.Fields(tc.cmd), &out, &diag); code != 0 || diag.Len() > 0 || !strings.Contains(out.String(), tc.expected) {
			t.Fatalf("%s: %d %s %s", tc.cmd, code, out.String(), diag.String())
		}
	}
	var out, diag bytes.Buffer
	if code := a.Run(t.Context(), []string{"status", "--url", "private"}, &out, &diag); code != 2 || out.Len() > 0 || diag.Len() == 0 || strings.Contains(diag.String(), "private") {
		t.Fatalf("unsafe diagnostic %d %s %s", code, out.String(), diag.String())
	}
}
