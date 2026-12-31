package report_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/evidence"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/report"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func ledger(t *testing.T, scene string) []evidence.Evidence {
	t.Helper()
	w := inv.Workflow{Source: source.DemoIncident(scene), Model: inv.OfflinePlanner{}, ModelName: "offline"}
	goal := inv.Login
	if scene == "backup" {
		goal = inv.Backup
	}
	run, err := w.Run(t.Context(), ops.Target{Environment: "demo", App: "shop"}, goal, inv.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return run.Evidence
}

const valid = `{"claims":[{"kind":"confirmed","fact_key":"db_timeout","evidence_ids":["E004"]}],"next_check":"trace"}`

func TestRealIDWrongFact(t *testing.T) {
	set := ledger(t, "counter")
	for _, p := range []string{
		strings.Replace(valid, "E004", "E005", 1),
		strings.Replace(valid, `"E004"`, `"E004","E005"`, 1),
		`{"claims":[{"kind":"confirmed","fact_key":"pool_waits_rising","evidence_ids":["E005"]}],"next_check":"trace"}`,
		`{"claims":[{"kind":"confirmed","fact_key":"db_timeout","evidence_ids":["E004"]},{"kind":"hypothesis","fact_key":"pool_pressure","evidence_ids":["E004","E005"]}],"next_check":"trace"}`,
	} {
		got, err := report.Build([]byte(p), set)
		if !errors.Is(err, report.ErrUnsupported) || got.Status != "partial" || len(got.Evidence) != 5 || len(got.Confirmed)+len(got.Hypotheses)+len(got.NextChecks) != 0 || !strings.Contains(got.Evidence[4].Summary, "2 → 2") {
			t.Fatalf("%s: %+v %v", p, got, err)
		}
	}
}

func TestForgedID(t *testing.T) {
	got, err := report.Build([]byte(strings.Replace(valid, "E004", "E999", 1)), ledger(t, "counter"))
	if !errors.Is(err, report.ErrReference) || got.StopReason != "invalid_reference" {
		t.Fatal(got, err)
	}
}

func TestRuledOutNeedsActualTraffic(t *testing.T) {
	p := []byte(`{"claims":[{"kind":"ruled_out","fact_key":"api_has_traffic","evidence_ids":["E002"]}],"next_check":"trace"}`)
	r, err := report.Build(p, ledger(t, "pool"))
	if err != nil || len(r.RuledOut) != 1 || !strings.Contains(r.RuledOut[0].Text, "200") {
		t.Fatal(r, err)
	}
	for _, scene := range []string{"idle", "gap"} {
		if _, err := report.Build(p, ledger(t, scene)); !errors.Is(err, report.ErrUnsupported) {
			t.Fatal(scene, err)
		}
	}
}

func TestNoTrafficCannotProveRecovery(t *testing.T) {
	got, err := report.Build([]byte(`{"claims":[{"kind":"confirmed","fact_key":"recovered","evidence_ids":["E002"]}],"next_check":"traffic"}`), ledger(t, "idle"))
	if !errors.Is(err, report.ErrUnsupported) || got.Evidence[1].Quality != "no_data" {
		t.Fatal(got, err)
	}
}

func TestCounterevidenceSurvivesSelection(t *testing.T) {
	set := ledger(t, "counter")
	r, err := report.Build([]byte(valid), set)
	if err != nil || r.SchemaVersion != 1 || r.RunID != set[0].RunID || r.Status != "completed" || r.Scope.Target != "demo/shop" || len(r.Confirmed) != 1 || !strings.Contains(r.Confirmed[0].Text, "3 条") || len(r.Counterevidence) != 1 || r.Counterevidence[0].EvidenceIDs[0] != "E005" || len(r.Hypotheses) != 0 || len(r.Unchecked) == 0 || len(r.NextChecks) != 1 {
		t.Fatal(r, err)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "instance_ids") || strings.Contains(string(raw), "gw-a") {
		t.Fatal(string(raw))
	}
}

func TestCorrelationLimits(t *testing.T) {
	set := ledger(t, "pool")
	const proposal = `{"claims":[{"kind":"hypothesis","fact_key":"pool_pressure","evidence_ids":["E005","E004"]}],"next_check":"trace"}`
	r, err := report.Build([]byte(proposal), set)
	if err != nil || len(r.Hypotheses) != 1 || !strings.Contains(r.Hypotheses[0].Text, "无法证明") {
		t.Fatal(r, err)
	}
	for _, p := range []string{
		strings.Replace(proposal, "hypothesis", "confirmed", 1),
		strings.Replace(proposal, `"E005","E004"`, `"E005"`, 1),
		strings.Replace(proposal, "pool_pressure", "db_root_cause", 1),
	} {
		if _, err := report.Build([]byte(p), set); !errors.Is(err, report.ErrUnsupported) {
			t.Fatal(p, err)
		}
	}
	if _, err := report.Build([]byte(proposal), ledger(t, "logs-down")); !errors.Is(err, report.ErrUnsupported) {
		t.Fatal(err)
	}
}

func TestStructureRejectsAmbiguityBeforeCheckingFacts(t *testing.T) {
	set := ledger(t, "counter")
	for _, p := range []string{"", "null", "{}", valid + "{}", strings.Repeat(" ", 2049) + valid,
		strings.Replace(valid, `"kind":`, `"k\u0069nd":"confirmed","kind":`, 1),
		strings.Replace(valid, "claims", "Claims", 1),
		strings.Replace(valid, `"E004"`, `"E004","E004"`, 1),
		strings.Replace(valid, `"E004"`, "null", 1),
		strings.Replace(valid, `"confirmed"`, `"confirmed","text":"PRIVATE"`, 1),
		strings.Replace(valid, `"trace"`, `"trace","raw":"PRIVATE"`, 1),
		strings.Replace(valid, `"trace"`, `"restart"`, 1),
		strings.Replace(valid, `"trace"`, "null", 1),
	} {
		r, err := report.Build([]byte(p), set)
		raw, _ := json.Marshal(r)
		if !errors.Is(err, report.ErrStructure) || r.Status != "partial" || strings.Contains(string(raw)+err.Error(), "PRIVATE") {
			t.Fatalf("%s: %v", p, err)
		}
	}
}

func TestContextAndLedger(t *testing.T) {
	set := ledger(t, "counter")
	if _, err := report.Build([]byte(strings.Replace(valid, "trace", "backup", 1)), set); !errors.Is(err, report.ErrPolicy) {
		t.Fatal(err)
	}
	set[4] = ledger(t, "pool")[4]
	for _, bad := range [][]evidence.Evidence{nil, set} {
		r, err := report.Build([]byte(valid), bad)
		if !errors.Is(err, report.ErrLedger) || r.Status != "failed" || len(r.Evidence) != 0 {
			t.Fatal(err, r)
		}
	}
	r, err := report.Build([]byte(valid), set[:4])
	if !errors.Is(err, report.ErrIncomplete) || len(r.Evidence) != 4 || r.Status != "partial" {
		t.Fatal(err, r)
	}
}
