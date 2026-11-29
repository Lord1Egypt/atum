package api

import (
	"testing"

	"github.com/Lord1Egypt/atum/internal/config"
)

// External MCP servers are not connected without an operator attestation of
// provider-enforced read-only credentials and an allowlist (R05).
func TestMCPServerRequiresAttestationAndAllowlist(t *testing.T) {
	cases := []struct {
		e  config.MCPServerEntry
		ok bool
	}{
		{config.MCPServerEntry{Name: "a", AllowTools: []string{"get_quote"}}, false},
		{config.MCPServerEntry{Name: "b", AttestReadOnly: true}, false},
		{config.MCPServerEntry{Name: "c", AttestReadOnly: true, AllowTools: []string{"get_quote"}}, true},
	}
	for _, c := range cases {
		if err := mcpServerAllowed(c.e); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.e.Name, err)
		}
	}
}
