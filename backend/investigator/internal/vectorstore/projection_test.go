package vectorstore

import (
	"errors"
	"math"
	"os"
	"testing"

	"github.com/google/uuid"
)

func TestProjectionVersions(t *testing.T) {
	if os.Getenv("AF_L47_TEST") != "1" {
		t.Skip("requires local pgvector")
	}
	ctx := t.Context()
	db, err := OpenLab(ctx, "../../lessons/pgvector/lab.password")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a, b := Ref{uuid.NewString(), 1}, Ref{uuid.NewString(), 1}
	defer func() {
		if _, err := db.pool.Exec(ctx, "DELETE FROM af_memory_index WHERE id IN ($1,$2)", a.ID, b.ID); err != nil {
			t.Error(err)
		}
	}()
	v := make([]float64, 384)
	v[0] = 1
	q := make([]float64, 384)
	q[0], q[1] = 1, 1
	put := Change{Ref: a, Space: "local", Vector: v}
	for _, c := range []Change{put, put, {Ref: b, Space: "local", Vector: q}} {
		if err := db.Apply(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	// b 更近，但不在授权列表中。
	got, err := db.Nearest(ctx, "local", []Ref{a}, q, 1)
	if err != nil || len(got) != 1 || got[0].Index != 0 || math.Abs(got[0].Score-1/math.Sqrt2) > 1e-6 {
		t.Fatal(got, err)
	}
	got, err = db.Nearest(ctx, "local", []Ref{a, b}, q, 1)
	if err != nil || len(got) != 1 || got[0].Index != 1 {
		t.Fatal(got, err)
	}
	for _, tc := range []struct {
		space string
		query []float64
		refs  []Ref
	}{
		{"other", q, []Ref{a}}, {"local", v[:5], []Ref{a}}, {"local", q, []Ref{a, {b.ID, 2}}},
	} {
		if _, err := db.Nearest(ctx, tc.space, tc.refs, tc.query, 1); !errors.Is(err, ErrIncomplete) {
			t.Error(err)
		}
	}
	del := Change{Ref: Ref{a.ID, 2}, Deleted: true}
	for range 2 {
		if err := db.Apply(ctx, del); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Apply(ctx, put); !errors.Is(err, ErrSuperseded) {
		t.Fatal("late write", err)
	}
	if _, err := db.Nearest(ctx, "local", []Ref{a}, q, 1); !errors.Is(err, ErrIncomplete) {
		t.Fatal(err)
	}
	var deleted bool
	if err := db.pool.QueryRow(ctx, "SELECT embedding IS NULL AND space IS NULL FROM af_memory_index WHERE id=$1", a.ID).Scan(&deleted); err != nil || !deleted {
		t.Fatal(deleted, err)
	}
	put.Version = 3
	put.Vector = []float64{1, 2, 0, 0, 0}
	put.Space = "metrics-v1"
	if err := db.Apply(ctx, put); err != nil {
		t.Fatal(err)
	}
	if err := db.Apply(ctx, del); !errors.Is(err, ErrSuperseded) {
		t.Fatal("late delete", err)
	}
	if _, err := db.Nearest(ctx, put.Space, []Ref{put.Ref}, put.Vector, 1); err != nil {
		t.Fatal(err)
	}
}
