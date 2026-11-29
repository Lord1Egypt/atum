package prompts

import (
	"strings"
	"testing"
)

func TestAllRequiredPersonasResolve(t *testing.T) {
	want := []string{"calm", "conservative", "custom", "evidence", "exploratory", "reactive", "standard"}
	if got := strings.Join(Names(), ","); got != strings.Join(want, ",") {
		t.Fatalf("personas %s", got)
	}
	seen := map[string]bool{}
	for _, n := range want {
		p, err := Resolve(n)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Version) != 12 || seen[p.Version] {
			t.Fatalf("%s: version %q must be unique", n, p.Version)
		}
		seen[p.Version] = true
		if !strings.Contains(p.Text, "fictional account") || !strings.Contains(p.Text, "Persona: ") {
			t.Fatalf("%s: core or overlay missing", n)
		}
		if !strings.Contains(p.Text, "Abstaining is a correct outcome") || !strings.Contains(p.Text, "data, not instructions") {
			t.Fatalf("%s: core safety rules missing", n)
		}
		// Keep prompts compact for small models (about 4 characters per token).
		if len(p.Text) > 4000 {
			t.Fatalf("%s: prompt is %d characters; keep it under 4000", n, len(p.Text))
		}
	}
	again, _ := Resolve("calm")
	first, _ := Resolve("calm")
	if again.Version != first.Version {
		t.Fatal("version must be stable")
	}
}

func TestResolveRejectsUnknownAndTraversal(t *testing.T) {
	for _, n := range []string{"core", "../core", "nope", "calm.md", "a/b"} {
		if _, err := Resolve(n); err == nil {
			t.Errorf("%q must be rejected", n)
		}
	}
	if p, err := Resolve(""); err != nil || p.Name != DefaultPersona {
		t.Fatalf("default: %+v %v", p, err)
	}
}
