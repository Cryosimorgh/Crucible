package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"
)

// All structured model stages use the same retry/validation policy. Transport
// failures are distinct from bad plans and context exhaustion is actionable.
type providerFailure struct {
	message      string
	temporary    bool
	contextLimit bool
}

func (e *providerFailure) Error() string { return e.message }
func contextFailure(err error) bool {
	var p *providerFailure
	return errors.As(err, &p) && p.contextLimit
}
func contextMessage(s string) bool {
	s = strings.ToLower(s)
	for _, k := range []string{"context_length_exceeded", "maximum context length", "context window", "context length", "context size", "context limit", "too many tokens", "input too long", "prompt too long", "max sequence length", "maximum sequence length", "token limit"} {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}
func boundedText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + " …"
}
func safeDiagnostic(err error, key string) string {
	return boundedText(strings.ReplaceAll(err.Error(), keyOrDummy(key), "[redacted]"), 1200)
}

type modelConfig struct{ endpoint, model, provider, key string }

// Optional, explicitly delimited context is expendable; the core task and exact
// evidence supplied for validation are not. Never silently truncate primary input.
func optionalContext(prompt string) (string, bool) {
	const begin = "[OPTIONAL_CONTEXT]"
	const end = "[/OPTIONAL_CONTEXT]"
	a := strings.LastIndex(prompt, begin)
	if a < 0 {
		return prompt, false
	}
	z := strings.Index(prompt[a+len(begin):], end)
	if z < 0 {
		return prompt, false
	}
	z += a + len(begin) + len(end)
	return prompt[:a] + "\n[Optional reference context omitted to fit model budget; do not infer missing evidence.]\n" + prompt[z:], true
}
func fitPrompt(system, prompt string, budget int) (string, error) {
	if budget == 0 {
		return prompt, nil
	}
	for len(system)+len(prompt) > budget {
		next, ok := optionalContext(prompt)
		if !ok {
			return "", &providerFailure{message: fmt.Sprintf("required context exceeds configured input budget (%d bytes); partition the task", budget), contextLimit: true}
		}
		prompt = next
	}
	return prompt, nil
}
func (s *Server) structured(cfg modelConfig, system, prompt string, out any, validate func() error, onRetry func(int, error) bool) error {
	stage := modelStage(system)
	if stage != "benchmark" && stage != "planning" && stage != "council" {
		// Assessment stages must use only their assigned source, never outside evidence.
		if stage == "repair" || stage == "rethink" || stage == "revision" {
			prompt += s.prepText()
			if !strings.Contains(prompt, "External research evidence") {
				prompt += s.cachedEvidence()
			}
		}
	}
	base := prompt
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		fitted, e := fitPrompt(system, prompt, s.policy().ContextBytes)
		if e != nil {
			return e
		}
		if fitted != prompt {
			s.mu.Lock()
			s.eventLocked("Context budget: omitted optional reference context; primary task retained", "")
			s.mu.Unlock()
		}
		prompt = fitted
		var raw string
		for {
			ctx, cancel := s.ctx()
			raw, e = s.model(ctx, cfg.endpoint, cfg.model, cfg.provider, cfg.key, system, prompt)
			cancel()
			if !contextFailure(e) {
				break
			}
			next, ok := optionalContext(prompt)
			if !ok {
				break
			}
			prompt = next
			s.mu.Lock()
			s.eventLocked("Provider context limit: retrying with less optional context", "")
			s.mu.Unlock()
		}
		if e != nil {
			return e
		}
		reflect.ValueOf(out).Elem().SetZero()
		err = extractJSON(raw, out)
		if err == nil {
			err = validate()
		}
		if err == nil {
			return nil
		}
		again := true
		if onRetry != nil {
			again = onRetry(attempt, err)
		}
		if !again || attempt == 3 {
			break
		}
		prompt = base + "\nPrevious response failed validation: " + safeDiagnostic(err, cfg.key) + ". Correct the rejected response; return a fresh complete JSON object matching the requested schema. Quote supplied evidence exactly."
		if attempt == 2 {
			s.mu.Lock()
			topic := s.st.Topic
			s.mu.Unlock()
			prompt += s.researchFor(topic, "", modelStage(system)+" "+validationIssue(err), "recovery", false)
		}
	}
	return validationExhausted{err}
}

func (s *Server) model(ctx context.Context, endpoint, model, provider, key, system, prompt string) (string, error) {
	var err error
	for i := 0; i < 3; i++ {
		var out string
		out, err = s.modelOnce(ctx, endpoint, model, provider, key, system, prompt)
		if err == nil {
			return out, nil
		}
		var f *providerFailure
		if errors.As(err, &f) && (!f.temporary || f.contextLimit) {
			return "", err
		}
		if ctx.Err() != nil || i == 2 {
			return "", err
		}
		delay := 150 * time.Millisecond
		if f != nil && strings.HasPrefix(f.message, "model HTTP 429 ") {
			delay = time.Second
		}
		wait := time.NewTimer(time.Duration(1<<i) * delay)
		select {
		case <-ctx.Done():
			wait.Stop()
			return "", fmt.Errorf("model request ended: %w", ctx.Err())
		case <-wait.C:
		}
	}
	return "", err
}
