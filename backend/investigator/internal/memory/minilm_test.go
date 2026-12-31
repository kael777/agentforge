package memory

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestMiniLM(t *testing.T) {
	if _, err := NewMiniLM("", t.TempDir()); err == nil {
		t.Fatal("missing interpreter")
	}
	if _, err := NewMiniLM("python", t.TempDir()); err == nil {
		t.Fatal("missing model")
	}
	python := os.Getenv("AF_L48_PYTHON")
	if python == "" {
		t.Skip("optional local ONNX model")
	}
	e, err := NewMiniLM(python, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	a, err := e.Embed(ctx, "API gateway timeout")
	if err != nil || len(a) != 384 {
		t.Fatal(err, len(a))
	}
	b, err := e.Embed(ctx, "The gateway timed out")
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.Embed(ctx, "Summer apples are sweet")
	if err != nil {
		t.Fatal(err)
	}
	ab, _ := Cosine(a, b)
	ac, _ := Cosine(a, c)
	if ab <= ac {
		t.Fatal(ab, ac)
	}
	t.Logf("MiniLM: 384d, related %.3f unrelated %.3f", ab, ac)
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, err := e.Embed(cancelled, "test"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
