package vectorstore

import (
	"github.com/google/uuid"
	"os"
	"slices"
	"testing"
)

func TestCompareProjection(t *testing.T) {
	if os.Getenv("AF_L47_TEST") != "1" {
		t.Skip("requires pgvector")
	}
	ctx := t.Context()
	db, err := OpenLab(ctx, "../../lessons/pgvector/lab.password")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	item := Change{Ref: Ref{uuid.NewString(), 2}, Space: "a", Vector: []float64{1, 0.123456789, 2}}
	deleted := Change{Ref: Ref{uuid.NewString(), 2}, Deleted: true}
	defer func() {
		if _, err := db.pool.Exec(ctx, "DELETE FROM af_memory_index WHERE id IN ($1,$2)", item.ID, deleted.ID); err != nil {
			t.Error(err)
		}
	}()
	for _, c := range []Change{item, deleted} {
		if err := db.Apply(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	cases := []Change{item, deleted, item, item, item, item, item, item, deleted, item}
	cases[2].ID = uuid.NewString()
	cases[3].Version++
	cases[4].Version--
	cases[5].Space = "b"
	cases[6].Vector = []float64{1, 2}
	cases[7].Vector = []float64{1, 0, 2}
	cases[8].ID = item.ID
	cases[9].ID = deleted.ID
	got, err := db.Compare(ctx, cases)
	want := []Drift{Equal, Equal, Missing, Behind, Ahead, Changed, Changed, Changed, Changed, Changed}
	if err != nil || !slices.Equal(got, want) {
		t.Fatal(got, err)
	}
}
