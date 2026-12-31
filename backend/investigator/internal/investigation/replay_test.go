package investigation_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

func TestReplayUsesReadingsAndRedactsScope(t *testing.T) {
	for _, scene := range []string{"pool", "counter", "429", "backup", "idle", "quiet", "gap", "logs-down"} {
		t.Run(scene, func(t *testing.T) {
			g := inv.Login
			if scene == "backup" {
				g = inv.Backup
			}
			r, err := classroom(scene).Run(t.Context(), shop, g, inv.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			snap, err := inv.Replay(r.Evidence)
			if err != nil || snap.Goal != g || snap.RunID == "" || !reflect.DeepEqual(snap.Conclusion, r.Conclusion) {
				t.Fatal(err, snap)
			}
			raw, _ := json.Marshal(snap.Readings)
			for _, secret := range []string{"scope", "api-03", "gw-a", "instance_ids", "missing"} {
				if strings.Contains(string(raw), secret) {
					t.Fatal(string(raw))
				}
			}
			if !inv.VerifyReadings(g, snap.Readings, snap.Facts, snap.Conclusion) {
				t.Fatal("rejected valid readings")
			}
			snap.Readings[0] = json.RawMessage(`{}`)
			if inv.VerifyReadings(g, snap.Readings, snap.Facts, snap.Conclusion) {
				t.Fatal("accepted missing measurements")
			}
		})
	}
}

func TestReplayRejectsInvalidLedger(t *testing.T) {
	for _, mode := range []string{"empty", "late_route", "mixed_run", "id", "tool", "scope", "revision", "window", "missing_count", "null_count", "duplicate_count", "extra", "out_of_order", "overflow"} {
		t.Run(mode, func(t *testing.T) {
			r, err := classroom("counter").Run(t.Context(), shop, inv.Login, inv.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			set := r.Evidence
			replace := func(from, to string) {
				changed := bytes.Replace(set[4].Data, []byte(from), []byte(to), 1)
				if bytes.Equal(set[4].Data, changed) {
					t.Fatalf("no field %s in %s", from, set[4].Data)
				}
				set[4].Data = changed
			}
			switch mode {
			case "empty":
				set = nil
			case "late_route":
				set[0].Data = bytes.Replace(set[0].Data, []byte(`"observed":3`), []byte(`"observed":2,"missing":["api-03"]`), 1)
				if _, err := inv.Replay(set[:2]); err != nil {
					t.Fatal("expected a valid baseline with a sampling gap")
				}
			case "mixed_run":
				other, err := classroom("pool").Run(t.Context(), shop, inv.Login, inv.Limits{})
				if err != nil {
					t.Fatal(err)
				}
				set[4] = other.Evidence[4]
			case "id":
				set[4].ID = "E001"
			case "tool":
				set[4].Tool = "error_signals"
			case "scope":
				replace("demo/shop", "demo/blog")
			case "revision":
				replace(`"revision":7`, `"revision":8`)
			case "window":
				replace("10:15:00", "10:30:00")
			case "missing_count":
				replace(`"waits":2,`, "")
			case "null_count":
				replace(`"waits":2`, `"waits":null`)
			case "duplicate_count":
				replace(`"waits":2`, `"waits":9,"waits":2`)
			case "extra":
				replace(`"waits":2`, `"waits":2,"log":"PRIVATE"`)
			case "out_of_order":
				set[1], set[2] = set[2], set[1]
				set[1].ID, set[2].ID = "E002", "E003"
			case "overflow":
				set[4].Data = bytes.Repeat([]byte(" "), 8193)
			}
			if _, err := inv.Replay(set); err == nil {
				t.Fatal("accepted invalid ledger")
			}
		})
	}
}
