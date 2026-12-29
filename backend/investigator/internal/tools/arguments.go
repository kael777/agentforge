package tools

import (
	"bytes"
	"encoding/json"
)

// ValidateArguments ensures that model-supplied arguments contain exactly one
// JSON object. Tool-specific validation is performed by DecodeArguments and by
// the concrete tool.
func ValidateArguments(arguments json.RawMessage) error {
	if len(bytes.TrimSpace(arguments)) == 0 {
		return NewExecutionError(ErrorCodeInvalidArgs, "arguments must contain a JSON object", nil)
	}

	decoder := json.NewDecoder(bytes.NewReader(arguments))
	first, err := decoder.Token()
	if err != nil || first != json.Delim('{') || !json.Valid(arguments) {
		return NewExecutionError(ErrorCodeInvalidArgs, "arguments must contain one valid JSON object", err)
	}
	// 直接解码到 map 会丢掉重复键。逐个读取顶层参数名，包含转义写法。
	seen := make(map[string]bool)
	for decoder.More() {
		key, err := decoder.Token()
		name, ok := key.(string)
		if err != nil || !ok || seen[name] {
			return NewExecutionError(ErrorCodeInvalidArgs, "invalid or duplicate argument", err)
		}
		seen[name] = true
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return NewExecutionError(ErrorCodeInvalidArgs, "invalid argument", err)
		}
	}
	return nil
}

// DecodeArguments strictly decodes tool arguments and rejects unknown fields.
// Required-field and value constraints remain the concrete tool's
// responsibility.
func DecodeArguments(arguments json.RawMessage, target any) error {
	if err := ValidateArguments(arguments); err != nil {
		return err
	}

	decoder := json.NewDecoder(bytes.NewReader(arguments))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return NewExecutionError(ErrorCodeInvalidArgs, "arguments do not match the tool input", err)
	}
	return nil
}
