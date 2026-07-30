package models

import (
	"os"
	"path/filepath"
	"testing"
)

// writeCatalog drops a models-store.json fixture into a fake pi config dir and
// points PI_CODING_AGENT_DIR at it.
func writeCatalog(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, storeFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	Reset()
	t.Cleanup(Reset)
}

func TestConfigDirHonoursEnv(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", "/custom/pi")
	if got := ConfigDir(); got != "/custom/pi" {
		t.Errorf("ConfigDir() = %q", got)
	}
}

func TestConfigDirDefault(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", "")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	want := filepath.Join(home, ".pi", "agent")
	if got := ConfigDir(); got != want {
		t.Errorf("ConfigDir() = %q, want %q", got, want)
	}
}

func TestContextWindowForProviderAndModel(t *testing.T) {
	writeCatalog(t, `{
	  "opencode": {"models": [
	    {"id":"kimi-k3","contextWindow":200000},
	    {"id":"claude-fable-5","contextWindow":1000000}
	  ]},
	  "anthropic": {"models": [
	    {"id":"claude-opus-4-5","contextWindow":1000000}
	  ]}
	}`)

	tests := []struct {
		provider string
		model    string
		want     int64
	}{
		{"opencode", "kimi-k3", 200_000},
		{"opencode", "claude-fable-5", 1_000_000},
		{"anthropic", "claude-opus-4-5", 1_000_000},
		// Provider mismatch still resolves by model id (proxies relabel these).
		{"someproxy", "claude-opus-4-5", 1_000_000},
		// Namespaced ids fall back to the trailing segment.
		{"someproxy", "anthropic/claude-opus-4-5", 1_000_000},
		// Case-insensitive.
		{"OpenCode", "Kimi-K3", 200_000},
		// Unknown model → default floor.
		{"whoever", "mystery-model", DefaultContextWindow},
		{"", "", DefaultContextWindow},
	}

	for _, tc := range tests {
		if got := ContextWindowFor(tc.provider, tc.model); got != tc.want {
			t.Errorf("ContextWindowFor(%q, %q) = %d, want %d", tc.provider, tc.model, got, tc.want)
		}
	}
}

func TestContextWindowKeepsLargestForDuplicateIDs(t *testing.T) {
	// The same model can appear under several providers with different limits;
	// the id-only index should keep the largest so a percentage isn't inflated.
	writeCatalog(t, `{
	  "cheap": {"models": [{"id":"shared-model","contextWindow":100000}]},
	  "full":  {"models": [{"id":"shared-model","contextWindow":400000}]}
	}`)

	if got := ContextWindowFor("unknown-provider", "shared-model"); got != 400_000 {
		t.Errorf("ContextWindowFor = %d, want 400000", got)
	}
	// An exact provider match still wins over the id-only index.
	if got := ContextWindowFor("cheap", "shared-model"); got != 100_000 {
		t.Errorf("exact match = %d, want 100000", got)
	}
}

func TestContextWindowSkipsInvalidEntries(t *testing.T) {
	writeCatalog(t, `{"p": {"models": [
	  {"id":"","contextWindow":500000},
	  {"id":"zero","contextWindow":0},
	  {"id":"good","contextWindow":300000}
	]}}`)

	if got := ContextWindowFor("p", "zero"); got != DefaultContextWindow {
		t.Errorf("zero window → %d, want the default", got)
	}
	if got := ContextWindowFor("p", "good"); got != 300_000 {
		t.Errorf("good window → %d", got)
	}
}

func TestContextWindowWithMissingOrBrokenCatalog(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(t.TempDir(), "nonexistent"))
	Reset()
	t.Cleanup(Reset)
	if got := ContextWindowFor("anthropic", "claude-opus-4-5"); got != DefaultContextWindow {
		t.Errorf("missing catalog → %d, want the default", got)
	}

	writeCatalog(t, `{not json`)
	if got := ContextWindowFor("anthropic", "claude-opus-4-5"); got != DefaultContextWindow {
		t.Errorf("broken catalog → %d, want the default", got)
	}
}
