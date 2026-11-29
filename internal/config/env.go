package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// envOverrides lists the environment variables applied on top of the config
// file. Precedence: built-in defaults < config file < these variables.
var envOverrides = []struct {
	name  string
	apply func(c *Config, v string) error
}{
	{"ATUM_BIND_HOST", func(c *Config, v string) error { c.Server.Host = v; return nil }},
	{"ATUM_PORT", func(c *Config, v string) error {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return fmt.Errorf("must be a port number 1-65535")
		}
		c.Server.Port = p
		return nil
	}},
	{"ATUM_DATA_DIR", func(c *Config, v string) error {
		c.Database.Path = filepath.Join(v, "atum.db")
		c.Vault.Path = filepath.Join(v, "vault.enc")
		return nil
	}},
	{"ATUM_STATIC_DIR", func(c *Config, v string) error { c.Server.StaticDir = v; return nil }},
	{"ATUM_ALLOWED_ORIGINS", func(c *Config, v string) error {
		var origins []string
		for _, o := range strings.Split(v, ",") {
			if o = strings.TrimSpace(o); o != "" {
				origins = append(origins, o)
			}
		}
		c.Server.AllowedOrigins = origins
		return nil
	}},
	{"ATUM_VIRTUAL_ACCOUNT", func(c *Config, v string) error { c.Virtual.Account = v; return nil }},
	{"ATUM_VIRTUAL_INITIAL_BALANCE", func(c *Config, v string) error { c.Virtual.InitialBalance = v; return nil }},
	{"ATUM_VIRTUAL_QUOTE_SOURCE", func(c *Config, v string) error { c.Virtual.QuoteSource = v; return nil }},
	{"ATUM_AGENT_WATCHLIST", func(c *Config, v string) error {
		var list []string
		for _, s := range strings.Split(v, ",") {
			if s = strings.TrimSpace(s); s != "" {
				list = append(list, s)
			}
		}
		c.Agent.Watchlist = list
		return nil
	}},
}

// ApplyEnv applies the supported environment overrides. An invalid value is
// an error rather than being ignored.
func (c *Config) ApplyEnv() error {
	for _, o := range envOverrides {
		v, ok := os.LookupEnv(o.name)
		if !ok || strings.TrimSpace(v) == "" {
			continue
		}
		if err := o.apply(c, strings.TrimSpace(v)); err != nil {
			return fmt.Errorf("%s: %w", o.name, err)
		}
	}
	return nil
}
