package main

import (
	"context"
	"io"
	"os"
	"slices"
	"testing"
)

func TestStoreFlags(t *testing.T) {
	for _, args := range [][]string{{"-graph", "-pg"}, {"-graph", "-chroma", "python"}} {
		if err := run(t.Context(), io.Discard, args); err == nil {
			t.Fatal(args)
		}
	}
}

func TestStoreEvaluation(t *testing.T) {
	if os.Getenv("AF_L47_TEST") == "1" {
		t.Run("pg", func(t *testing.T) { compareStore(t, postgresBackend("../../lessons/pgvector/lab.password")) })
	}
	if python := os.Getenv("AF_L47_CHROMA"); python != "" {
		t.Run("chroma", func(t *testing.T) { compareStore(t, chromaBackend(python)) })
	}
	if os.Getenv("AF_L47_TEST") != "1" && os.Getenv("AF_L47_CHROMA") == "" {
		t.Skip("opt in to local backends")
	}
}

func compareStore(t *testing.T, b backend) {
	ctx, cancel := context.WithTimeout(t.Context(), storeTimeout)
	defer cancel()
	for _, challenge := range []bool{false, true} {
		r, err := evaluate(ctx, 1, challenge, b)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Methods) != 9 {
			t.Fatal("missing methods")
		}
		for j, i := range []int{1, 3, 4} {
			base, actual := r.Methods[i], r.Methods[6+j]
			if actual.Reference != base.Mode || actual.SameRanking != len(base.Rows) {
				t.Errorf("incorrect agreement %s vs %s: %d/%d", actual.Mode, actual.Reference, actual.SameRanking, len(base.Rows))
			}
			if len(base.Rows) != len(actual.Rows) || base.Stats.Positives != actual.Stats.Positives {
				t.Fatal(actual.Stats)
			}
			for n, row := range base.Rows {
				if !slices.Equal(row.Found, actual.Rows[n].Found) {
					t.Errorf("%s %q got %v, Go %v", actual.Mode, row.Query, actual.Rows[n].Found, row.Found)
				}
			}
		}
	}
}
