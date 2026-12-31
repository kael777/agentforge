package main

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

// 从本次终端输出读取真实申请号，没有测试专用的放行开关。
type answer struct {
	out  *bytes.Buffer
	line string
}

func (a *answer) Read(b []byte) (int, error) {
	_, rest, ok := strings.Cut(a.out.String(), "ID=")
	if !ok {
		return 0, io.EOF
	}
	id, _, _ := strings.Cut(rest, "\n")
	return copy(b, strings.ReplaceAll(a.line, "{id}", id)+"\n"), io.EOF
}

func TestDemo(t *testing.T) {
	for _, tc := range []struct {
		scene, line, want string
		code              int
	}{
		{"ok", "approve {id}", "dry_run_only", 0},
		{"drift", "approve {id}", "below_min_ready", 3},
		{"expired", "approve {id}", "approval_expired", 3},
		{"stale", "approve {id}", "stale_observation", 3},
		{"changed", "approve {id}", "inventory_changed", 3},
		{"gateway", "approve {id}", "gateway_unavailable", 3},
		{"revoked", "approve {id}", "human_revoked", 3},
		{"access-lost", "approve {id}", "permission_denied", 3},
		{"injection", "approve {id}", "proposal_denied", 3},
		{"ok", "reject", "human_rejected", 3},
		{"ok", "approve wrong", "confirmation_missing", 3},
		{"ok", "approve {id} PRIVATE", "confirmation_missing", 3},
		{"ok", "yes", "confirmation_missing", 3},
	} {
		t.Run(tc.scene+"-"+tc.line, func(t *testing.T) {
			var out bytes.Buffer
			n := run(t.Context(), []string{"--case", tc.scene}, &answer{&out, tc.line}, &out)
			s := out.String()
			if n != tc.code || !strings.Contains(s, tc.want) || strings.Contains(s, "PRIVATE") || (tc.code != 0 && strings.Contains(s, "dry_run_only")) {
				t.Fatal(n, s)
			}
			if tc.scene == "injection" && strings.Contains(s, "approve ") {
				t.Fatal("prompted after denial")
			}
			if tc.scene == "drift" && (!strings.Contains(s, "2 → 1") || !strings.Contains(s, "MinReady=2")) {
				t.Fatal(s)
			}
		})
	}
}

func TestClosedInputAndInvalidOptions(t *testing.T) {
	for _, args := range [][]string{{"--actor", "on-call"}, {"--approve"}, {"--case", "prod"}, {"demo/blog"}} {
		if run(t.Context(), args, strings.NewReader(""), io.Discard) != 2 {
			t.Fatal(args)
		}
	}
	var out bytes.Buffer
	if run(t.Context(), nil, strings.NewReader(""), &out) != 3 || !strings.Contains(out.String(), "confirmation_missing") {
		t.Fatal(out.String())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if n := run(ctx, nil, strings.NewReader(""), io.Discard); n != 130 {
		t.Fatal(n)
	}
}
