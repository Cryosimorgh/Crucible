package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// Preserve the entire assignment when the model returns structured instructions
// rather than a single prose string. The existing resolveGroup validator still
// enforces the exact editable node set and nonempty bounded assignments.
func resolutionText(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return "", fmt.Errorf("missing resolution text")
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", err
		}
		if strings.TrimSpace(s) == "" {
			return "", fmt.Errorf("empty resolution text")
		}
		return s, nil
	}
	switch raw[0] {
	case '{', '[':
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return "", err
		}
		if !hasResolutionContent(v) {
			return "", fmt.Errorf("empty structured resolution text")
		}
		var b bytes.Buffer
		if err := json.Compact(&b, raw); err != nil {
			return "", err
		}
		return b.String(), nil
	default:
		return "", fmt.Errorf("expected resolution string, object or array")
	}
}
func hasResolutionContent(v any) bool {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x) != ""
	case map[string]any:
		for _, a := range x {
			if hasResolutionContent(a) {
				return true
			}
		}
	case []any:
		for _, a := range x {
			if hasResolutionContent(a) {
				return true
			}
		}
	}
	return false
}
func (r *Resolution) UnmarshalJSON(b []byte) error {
	var wire struct {
		Policy  json.RawMessage            `json:"policy"`
		Targets map[string]json.RawMessage `json:"targets"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		return err
	}
	p, err := resolutionText(wire.Policy)
	if err != nil {
		return fmt.Errorf("policy: %w", err)
	}
	if len(wire.Targets) == 0 {
		return fmt.Errorf("missing resolution targets")
	}
	out := Resolution{Policy: p, Targets: map[string]string{}}
	for id, raw := range wire.Targets {
		v, e := resolutionText(raw)
		if e != nil {
			return fmt.Errorf("target %s: %w", id, e)
		}
		out.Targets[id] = v
	}
	*r = out
	return nil
}
