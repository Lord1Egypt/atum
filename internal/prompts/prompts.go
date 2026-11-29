// Package prompts holds ATUM's reviewed, versioned trading-agent prompts: a
// core research contract plus one overlay per persona. Prompt text changes
// only through code review; the content hash identifies the exact version
// used by each experiment.
package prompts

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

//go:embed trading/*.md
var files embed.FS

// DefaultPersona is used when an experiment names none.
const DefaultPersona = "standard"

// Persona is one resolved prompt: the core contract plus the persona overlay.
type Persona struct {
	Name string `json:"name"`
	// Version is the first 12 hex characters of the SHA-256 of Text.
	Version string `json:"version"`
	Text    string `json:"text"`
}

// Names lists the available personas, sorted.
func Names() []string {
	entries, _ := files.ReadDir("trading")
	var out []string
	for _, e := range entries {
		n := strings.TrimSuffix(e.Name(), ".md")
		if n != "core" {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// Resolve returns the effective prompt for a persona ("" means the default).
func Resolve(name string) (Persona, error) {
	if name == "" {
		name = DefaultPersona
	}
	if name == "core" || strings.ContainsAny(name, "/\\.") {
		return Persona{}, fmt.Errorf("prompts: unknown persona %q", name)
	}
	overlay, err := files.ReadFile("trading/" + name + ".md")
	if err != nil {
		return Persona{}, fmt.Errorf("prompts: unknown persona %q (available: %s)", name, strings.Join(Names(), ", "))
	}
	core, err := files.ReadFile("trading/core.md")
	if err != nil {
		return Persona{}, err
	}
	text := strings.TrimSpace(string(core)) + "\n\n" + strings.TrimSpace(string(overlay)) + "\n"
	sum := sha256.Sum256([]byte(text))
	return Persona{Name: name, Version: hex.EncodeToString(sum[:])[:12], Text: text}, nil
}
