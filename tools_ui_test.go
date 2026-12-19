package main

import (
	"regexp"
	"strings"
	"testing"
)

func TestV16ToolsDOMReferences(t *testing.T) {
	for _, html := range []string{toolsPage, globalPolicyPage} {
		ids := map[string]bool{}
		for _, m := range regexp.MustCompile(`\bid="([\w-]+)"`).FindAllStringSubmatch(html, -1) {
			if ids[m[1]] {
				t.Fatalf("duplicate DOM id %s", m[1])
			}
			ids[m[1]] = true
		}
		for _, m := range regexp.MustCompile(`\bel\('([\w-]+)'\)`).FindAllStringSubmatch(html, -1) {
			if !ids[m[1]] {
				t.Fatalf("missing DOM id %s", m[1])
			}
		}
	}
	for _, id := range []string{"researchPanel", "tracePanel", "benchPanel", "revPanel", "metricsPanel", "improvePanel", "policyPanel"} {
		if !strings.Contains(page, `href="tools#`+id+`"`) {
			t.Fatalf("missing workspace link %s", id)
		}
	}
}
