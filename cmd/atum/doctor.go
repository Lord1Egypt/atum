package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/database"
	"github.com/Lord1Egypt/atum/internal/ledger"
	"github.com/Lord1Egypt/atum/internal/mcp"
	"github.com/Lord1Egypt/atum/internal/provider"
	"github.com/Lord1Egypt/atum/internal/security"
)

// Check outcomes, from best to worst.
const (
	checkReady    = "READY"
	checkDegraded = "DEGRADED"
	checkBlocked  = "BLOCKED"
)

type checkResult struct {
	name, status, detail string
}

// runDoctor inspects the installation and reports each check. It makes no
// network calls and never creates accounts, tokens or a missing database;
// on an existing database it applies pending schema migrations, as serve
// would. The overall result is the worst individual status.
func runDoctor() ([]checkResult, string) {
	var out []checkResult
	add := func(name, status, format string, a ...any) {
		out = append(out, checkResult{name, status, fmt.Sprintf(format, a...)})
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		add("config", checkBlocked, "cannot load %s: %v", configPath, err)
		return out, checkBlocked
	}
	if err := cfg.ApplyEnv(); err != nil {
		add("config", checkBlocked, "environment override: %v", err)
		return out, checkBlocked
	}
	add("config", checkReady, "%s loaded; listening on %s:%d", configPath, cfg.Server.Host, cfg.Server.Port)
	if cfg.Server.Host != "127.0.0.1" && cfg.Server.Host != "localhost" && cfg.Server.Host != "0.0.0.0" {
		add("bind", checkDegraded, "server.host %q is not loopback; put an authenticated HTTPS proxy in front", cfg.Server.Host)
	}

	dataDir := filepath.Dir(cfg.Database.Path)
	if info, err := os.Stat(dataDir); err != nil || !info.IsDir() {
		add("data dir", checkBlocked, "%s missing or not a directory", dataDir)
		return out, checkBlocked
	}
	probe := filepath.Join(dataDir, ".doctor-write-test")
	if f, err := os.OpenFile(probe, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err != nil {
		add("data dir", checkBlocked, "%s not writable: %v", dataDir, err)
	} else {
		f.Close()
		os.Remove(probe)
		add("data dir", checkReady, "%s writable", dataDir)
	}
	if free, ok := freeBytes(dataDir); ok {
		switch {
		case free < 100<<20:
			add("disk", checkBlocked, "%d MiB free in %s", free>>20, dataDir)
		case free < 1<<30:
			add("disk", checkDegraded, "%d MiB free in %s", free>>20, dataDir)
		default:
			add("disk", checkReady, "%d GiB free", free>>30)
		}
	}

	switch {
	case os.Getenv("ATUM_AUTH_SECRET_FILE") != "" || os.Getenv("ATUM_AUTH_TOKEN") != "":
		add("api token", checkReady, "supplied by environment")
	default:
		p := filepath.Join(dataDir, security.AuthTokenFileName)
		info, err := os.Stat(p)
		switch {
		case err != nil:
			add("api token", checkReady, "none yet; serve will generate %s", p)
		case info.Mode().Perm()&0o077 != 0:
			add("api token", checkDegraded, "%s is readable by others (mode %v); chmod 600", p, info.Mode().Perm())
		default:
			add("api token", checkReady, "%s (mode %v)", p, info.Mode().Perm())
		}
	}

	checkStorage(cfg, add)

	if !cfg.Virtual.Enabled {
		add("virtual venue", checkDegraded, "virtual.enabled is false; every order will be rejected")
	} else {
		switch src := cfg.Virtual.QuoteSource; {
		case src == "":
			add("quotes", checkDegraded, "virtual.quote_source is empty; virtual orders will be rejected (no prices)")
		case src == "synthetic":
			missing := []string{}
			for _, s := range cfg.Agent.Watchlist {
				if _, ok := cfg.Virtual.Synthetic.Symbols[s]; !ok {
					missing = append(missing, s)
				}
			}
			if len(missing) > 0 {
				add("quotes", checkDegraded, "synthetic quotes lack watchlist symbols %v", missing)
			} else {
				add("quotes", checkReady, "synthetic (not market data) for %d watchlist symbol(s)", len(cfg.Agent.Watchlist))
			}
		default:
			found := false
			for _, ex := range cfg.Exchanges {
				found = found || (ex.Name == src && ex.Enabled)
			}
			if found {
				add("quotes", checkReady, "read-only quotes from exchange %q (not checked: no network calls)", src)
			} else {
				add("quotes", checkBlocked, "virtual.quote_source %q is not an enabled exchange", src)
			}
		}
	}

	model := cfg.Agent.Model.Primary
	id, _, _ := strings.Cut(model, "/")
	switch {
	case model == "":
		add("model", checkDegraded, "agent.model.primary is empty; chat and experiments cannot run")
	case id == "mock":
		add("model", checkReady, "%s (scripted offline agent, no inference)", model)
	default:
		if prov, err := provider.Resolve(cfg.Providers, id); err != nil {
			add("model", checkBlocked, "%s: %v", model, err)
		} else {
			add("model", checkReady, "%s via %s (%s); credential present, not called", model, prov.ID, prov.BaseURL)
		}
	}

	for _, s := range cfg.MCP.Servers {
		if !s.Enabled {
			continue
		}
		var blocked []string
		for _, t := range s.AllowTools {
			if mcp.IsExecutionLike(t) {
				blocked = append(blocked, t)
			}
		}
		switch {
		case len(s.AllowTools) == 0:
			add("mcp "+s.Name, checkDegraded, "no allow_tools: the server will expose nothing")
		case len(blocked) > 0:
			add("mcp "+s.Name, checkDegraded, "allow_tools %v look like execution tools and will be refused", blocked)
		default:
			add("mcp "+s.Name, checkReady, "%d allowlisted tool(s)", len(s.AllowTools))
		}
	}

	return out, worst(out)
}

// checkStorage checks database integrity and reconciles every fictional
// account. A database that does not exist yet is reported, not created.
func checkStorage(cfg *config.Config, add func(name, status, format string, a ...any)) {
	if _, err := os.Stat(cfg.Database.Path); os.IsNotExist(err) {
		add("database", checkReady, "%s not created yet; serve will create it", cfg.Database.Path)
		return
	}
	db, err := database.Open(cfg.Database.Path)
	if err != nil {
		add("database", checkBlocked, "%v", err)
		return
	}
	defer db.Close()
	var integrity string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		add("database", checkBlocked, "integrity_check=%q err=%v", integrity, err)
	} else {
		add("database", checkReady, "%s integrity ok", cfg.Database.Path)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	store, err := ledger.NewStore(db)
	if err != nil {
		add("ledger", checkBlocked, "migrations: %v", err)
	} else if accts, err := store.Accounts(ctx); err != nil {
		add("ledger", checkBlocked, "%v", err)
	} else {
		bad := 0
		for _, a := range accts {
			if err := store.Reconcile(ctx, a.ID); err != nil {
				bad++
				add("ledger", checkBlocked, "account %s: %v", a.Name, err)
			}
		}
		if bad == 0 {
			add("ledger", checkReady, "%d fictional account(s) reconciled", len(accts))
		}
	}

}

func worst(results []checkResult) string {
	rank := map[string]int{checkReady: 0, checkDegraded: 1, checkBlocked: 2}
	w := checkReady
	for _, r := range results {
		if rank[r.status] > rank[w] {
			w = r.status
		}
	}
	return w
}

// doctor prints the checks and exits non-zero when any check is BLOCKED.
func doctor() error {
	results, overall := runDoctor()
	for _, r := range results {
		fmt.Printf("%-9s %-14s %s\n", r.status, r.name, r.detail)
	}
	fmt.Printf("\nOverall: %s\n", overall)
	if overall == checkBlocked {
		return fmt.Errorf("doctor found blocking problems")
	}
	return nil
}
