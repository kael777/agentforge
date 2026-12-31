package vectorstore

import (
	"context"
	"errors"
	"math"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestValidate(t *testing.T) {
	for _, v := range [][]float64{nil, {1, 2}, {0, 0, 0, 0, 0}, {1, 2, 3, 4, math.NaN()}, {math.Inf(1), 1, 1, 1, 1}, {math.MaxFloat64, 1, 0, 0, 0}, {1e-100, 0, 0, 0, 0}} {
		if _, err := vector(v); err == nil {
			t.Errorf("accepted %v", v)
		}
	}
	if _, err := vector([]float64{-1, 0, 0, 1, 0}); err != nil {
		t.Fatal(err)
	}
	valid := Scope{"alice", "demo/shop", "api", "metrics-v1", "x"}
	if err := valid.validate(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		scope := valid
		fields := []*string{&scope.Owner, &scope.Target, &scope.Service, &scope.Space, &scope.Collection}
		*fields[i] = " "
		if err := scope.validate(); err == nil {
			t.Fatal("missing scope field", i)
		}
	}
}

func TestPostgres(t *testing.T) {
	if os.Getenv("AF_L47_TEST") != "1" {
		t.Skip("start the local lab and set AF_L47_TEST=1")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const secret = "../../lessons/pgvector/lab.password"
	db, err := OpenLab(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var store VectorStore = db
	base := Scope{"alice", "demo/shop", "api", "metrics-v1", uuid.NewString()}
	v := []float64{1, 0, 0, 0, 0}
	first := Record{"a", 1, "it's $1", []float64{1, 1, 0, 0, 0}}
	second := Record{"b", 0, "second", first.Vector}
	if err := store.Upsert(ctx, base, []Record{first, second}); err != nil {
		t.Fatal(err)
	}
	// Only clean up this test's two randomly named collections.
	defer func() {
		clean, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.pool.Exec(clean, "DELETE FROM chunks WHERE collection IN ($1,$2)", base.Collection, base.Collection+"b"); err != nil {
			t.Error(err)
		}
	}()
	for i := 0; i < 5; i++ {
		other := base
		fields := []*string{&other.Owner, &other.Target, &other.Service, &other.Space, &other.Collection}
		*fields[i] += "b"
		if err := store.Upsert(ctx, other, []Record{{"a", 0, "closer", v}}); err != nil {
			t.Fatal(err)
		}
	}
	hits, err := store.Search(ctx, base, v, 1)
	if err != nil || len(hits) != 1 || hits[0].ID != "b" || math.Abs(hits[0].Similarity-1/math.Sqrt2) > 1e-6 {
		t.Fatal(hits, err)
	}
	first.Vector = v
	if err := store.Upsert(ctx, base, []Record{first}); err != nil {
		t.Fatal(err)
	}
	// A SQL error on the second row must roll back the first change.
	changed := first
	changed.Text = "should roll back"
	invalid := second
	invalid.Text = "bad\x00text"
	if err := store.Upsert(ctx, base, []Record{changed, invalid}); err == nil {
		t.Fatal("expected transaction failure")
	}

	reopened, err := OpenLab(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	hits, err = reopened.Search(ctx, base, v, 10)
	if err != nil || len(hits) != 2 || hits[0].ID != "a" || hits[0].Text != first.Text || hits[0].Similarity != 1 {
		t.Fatal(hits, err)
	}
	for range 2 {
		if err := store.Delete(ctx, base, "a"); err != nil {
			t.Fatal(err)
		}
	}
	hits, err = store.Search(ctx, base, v, 5)
	if err != nil || len(hits) != 1 || hits[0].ID != "b" {
		t.Fatal(hits, err)
	}
	other := base
	other.Owner += "b"
	if hits, err := store.Search(ctx, other, v, 1); err != nil || len(hits) != 1 || hits[0].ID != "a" {
		t.Fatal(hits, err)
	}
	if _, err := store.Search(ctx, base, v, 0); err == nil {
		t.Error("accepted k=0")
	}
	if _, err := store.Search(ctx, base, nil, 1); err == nil {
		t.Error("accepted nil vector")
	}
	if err := store.Delete(ctx, Scope{}, "a"); err == nil {
		t.Error("accepted missing scope")
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, err := store.Search(cancelled, base, v, 1); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}
