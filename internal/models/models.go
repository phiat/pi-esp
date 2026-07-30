// Package models resolves context-window sizes for pi models.
//
// pi is provider-agnostic: a session can switch between anthropic, openai,
// google, opencode, local llama.cpp, ... mid-conversation. Rather than
// hard-coding a table of model names (which would go stale immediately), we
// read pi's own catalog at ~/.pi/agent/models-store.json — the same file
// `pi --list-models` renders — and look models up by provider + id.
package models

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// DefaultContextWindow is used when a model isn't in the catalog. 200k is the
// common floor across current frontier models.
const DefaultContextWindow int64 = 200_000

// storeFile is the catalog filename inside the pi config directory.
const storeFile = "models-store.json"

// catalogEntry is one model record in models-store.json.
type catalogEntry struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Provider      string `json:"provider"`
	ContextWindow int64  `json:"contextWindow"`
}

// providerEntry is the per-provider object in models-store.json:
// {"opencode": {"models": [...]}, "anthropic": {"models": [...]}}
type providerEntry struct {
	Models []catalogEntry `json:"models"`
}

var (
	loadOnce sync.Once
	// byKey is "<provider>/<id>" → context window.
	byKey map[string]int64
	// byID is "<id>" → context window, for lookups where the session's
	// provider label doesn't match the catalog's (e.g. proxies).
	byID map[string]int64
)

// ConfigDir returns pi's config directory: $PI_CODING_AGENT_DIR, else ~/.pi/agent.
func ConfigDir() string {
	if dir := os.Getenv("PI_CODING_AGENT_DIR"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".pi/agent"
	}
	return filepath.Join(home, ".pi", "agent")
}

// load parses models-store.json once. A missing or malformed catalog leaves
// the maps empty, which makes every lookup fall through to the default.
func load() {
	byKey = make(map[string]int64)
	byID = make(map[string]int64)

	data, err := os.ReadFile(filepath.Join(ConfigDir(), storeFile))
	if err != nil {
		return
	}

	var store map[string]providerEntry
	if err := json.Unmarshal(data, &store); err != nil {
		return
	}

	for provider, entry := range store {
		for _, m := range entry.Models {
			if m.ContextWindow <= 0 {
				continue
			}
			id := m.ID
			if id == "" {
				continue
			}
			byKey[key(provider, id)] = m.ContextWindow
			// First writer wins for the id-only index so a provider that
			// reports a smaller window doesn't clobber a larger one
			// arbitrarily — keep the largest instead, it's the safer
			// denominator for a context-usage percentage.
			if prev, ok := byID[strings.ToLower(id)]; !ok || m.ContextWindow > prev {
				byID[strings.ToLower(id)] = m.ContextWindow
			}
		}
	}
}

func key(provider, id string) string {
	return strings.ToLower(provider) + "/" + strings.ToLower(id)
}

// ContextWindowFor returns the max context window in tokens for a
// provider/model pair, falling back to an id-only match and finally to
// DefaultContextWindow.
func ContextWindowFor(provider, modelID string) int64 {
	loadOnce.Do(load)

	if modelID == "" {
		return DefaultContextWindow
	}
	if w, ok := byKey[key(provider, modelID)]; ok {
		return w
	}
	if w, ok := byID[strings.ToLower(modelID)]; ok {
		return w
	}
	// Some providers namespace ids ("anthropic/claude-opus-4-5" as the id
	// itself, or "openai/gpt-5-codex"); retry on the trailing segment.
	if i := strings.LastIndex(modelID, "/"); i >= 0 && i < len(modelID)-1 {
		if w, ok := byID[strings.ToLower(modelID[i+1:])]; ok {
			return w
		}
	}
	return DefaultContextWindow
}

// Reset clears the cached catalog. Tests use it after pointing
// PI_CODING_AGENT_DIR at a fixture directory.
func Reset() {
	loadOnce = sync.Once{}
	byKey = nil
	byID = nil
}
