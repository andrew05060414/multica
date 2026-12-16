package daemon

import (
	"testing"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestCodexFallbackRuntimeCoverage(t *testing.T) {
	task := Task{Agent: &AgentData{Model: "primary", RuntimeConfig: []byte(`{"codex_fallback":{"from":"primary","to":"backup"}}`)}}
	providers := append([]string{}, agent.SupportedTypes...)
	for _, rt := range agent.BuiltinRuntimes {
		providers = append(providers, rt.ID)
	}
	for _, provider := range providers {
		t.Run(provider, func(t *testing.T) {
			backend, err := agent.ResolveBackend(provider, agent.Config{})
			if err != nil || backend == nil {
				t.Fatalf("resolve %s: %v", provider, err)
			}
			family, ok := agent.RuntimeProtocolFamily(provider)
			got := codexFallbackModel(task, provider, "primary")
			if !ok || (got == "backup") != (family == "codex") {
				t.Fatalf("family %s got %q", family, got)
			}
		})
	}
}

func TestCodexFallbackModel(t *testing.T) {
	const valid = `{"other":true,"codex_fallback":{"from":"primary","to":"group/backup"}}`
	for _, tc := range []struct{ name, config, want string }{
		{"enabled", valid, "group/backup"},
		{"absent", `{}`, ""},
		{"disabled", `{"codex_fallback":null}`, ""},
		{"stale", `{"codex_fallback":{"from":"old","to":"backup"}}`, ""},
		{"duplicate", `{"codex_fallback":{"from":"primary","to":"Primary"}}`, ""},
		{"arguments", `{"codex_fallback":{"from":"primary","to":"--model other"}}`, ""},
		{"extra fields", `{"codex_fallback":{"from":"primary","to":"backup","runtime":"other"}}`, ""},
		{"malformed", `{"codex_fallback":`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := Task{Agent: &AgentData{Model: "primary", RuntimeConfig: []byte(tc.config)}}
			if got := codexFallbackModel(task, "codex", "primary"); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if codexFallbackModel(task, "claude", "primary") != "" || codexFallbackModel(task, "codex", "other") != "" {
				t.Fatal("fallback crossed the configured provider or primary")
			}
			task.ModelOverride = "explicit"
			if codexFallbackModel(task, "codex", "primary") != "" {
				t.Fatal("fallback overrode a pinned model")
			}
		})
	}
}
