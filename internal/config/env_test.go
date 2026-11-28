package config

import (
	"os"
	"testing"
)

func TestApplyEnv(t *testing.T) {
	t.Setenv("ATUM_BIND_HOST", "0.0.0.0")
	t.Setenv("ATUM_PORT", "8088")
	t.Setenv("ATUM_DATA_DIR", "/var/lib/atum")
	t.Setenv("ATUM_ALLOWED_ORIGINS", "https://a.example, https://b.example")
	t.Setenv("ATUM_VIRTUAL_QUOTE_SOURCE", "synthetic")
	t.Setenv("ATUM_AGENT_WATCHLIST", "BTC/USDT,ETH/USDT")
	c, _ := Load("")
	if err := c.ApplyEnv(); err != nil {
		t.Fatal(err)
	}
	if c.Server.Host != "0.0.0.0" || c.Server.Port != 8088 || c.Database.Path != "/var/lib/atum/atum.db" ||
		len(c.Server.AllowedOrigins) != 2 || c.Server.AllowedOrigins[1] != "https://b.example" ||
		c.Virtual.QuoteSource != "synthetic" || len(c.Agent.Watchlist) != 2 {
		t.Fatalf("overrides not applied: %+v %+v %+v", c.Server, c.Database, c.Virtual)
	}

	t.Setenv("ATUM_PORT", "not-a-port")
	c, _ = Load("")
	if err := c.ApplyEnv(); err == nil {
		t.Fatal("invalid port must be an error")
	}
}

// The config file can hold credentials, so Save writes it owner-only, even
// when the file existed with wider permissions.
func TestSaveIsPrivate(t *testing.T) {
	p := t.TempDir() + "/atum.yaml"
	os.WriteFile(p, []byte("server: {}\n"), 0o644)
	c, _ := Load("")
	if err := Save(c, p); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(p)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
}
