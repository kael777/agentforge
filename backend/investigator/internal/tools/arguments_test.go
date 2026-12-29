package tools_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/tools"
)

func TestDecodeArgumentsRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	type input struct {
		Path string `json:"path"`
	}

	var target input
	err := tools.DecodeArguments(json.RawMessage(`{"path":"main.go","unexpected":true}`), &target)
	var executionErr *tools.ExecutionError
	if !errors.As(err, &executionErr) {
		t.Fatalf("decode error type = %T, want *tools.ExecutionError", err)
	}
	if executionErr.Code != tools.ErrorCodeInvalidArgs {
		t.Fatalf("decode error code = %q, want %q", executionErr.Code, tools.ErrorCodeInvalidArgs)
	}
}

func TestDecodeArgumentsAcceptsMatchingObject(t *testing.T) {
	t.Parallel()

	type input struct {
		Path string `json:"path"`
	}

	var target input
	err := tools.DecodeArguments(json.RawMessage(`{"path":"main.go"}`), &target)
	if err != nil {
		t.Fatalf("decode arguments: %v", err)
	}
	if target.Path != "main.go" {
		t.Fatalf("decoded path = %q, want main.go", target.Path)
	}
}

func TestDuplicateKeys(t *testing.T) {
	if err := tools.ValidateArguments([]byte(`{"app":"shop","\u0061pp":"blog"}`)); err == nil {
		t.Fatal("duplicate keys after JSON decoding")
	}
}

func TestValidateArgumentsRequiresJSONObject(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name      string
		arguments json.RawMessage
	}{
		{name: "empty", arguments: nil},
		{name: "invalid", arguments: json.RawMessage(`{"path":`)},
		{name: "array", arguments: json.RawMessage(`[]`)},
		{name: "null", arguments: json.RawMessage(`null`)},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if err := tools.ValidateArguments(test.arguments); err == nil {
				t.Fatal("validate arguments returned nil error")
			}
		})
	}
}
