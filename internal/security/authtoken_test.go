package security

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadOrCreateAuthTokenGeneratesOnce(t *testing.T) {
	t.Setenv("ATUM_AUTH_SECRET_FILE", "")
	t.Setenv("ATUM_AUTH_TOKEN", "")
	dir := t.TempDir()

	tok, src, err := LoadOrCreateAuthToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(tok) != 64 {
		t.Fatalf("expected 64 hex chars, got %d", len(tok))
	}
	if src == "" || filepath.Base(filepath.Dir(src)) == tok {
		t.Fatalf("unexpected source %q", src)
	}
	info, err := os.Stat(filepath.Join(dir, AuthTokenFileName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode %v, want 0600", info.Mode().Perm())
	}

	again, _, err := LoadOrCreateAuthToken(dir)
	if err != nil || again != tok {
		t.Fatalf("token should be reused, got %q err %v", again, err)
	}
}

func TestLoadOrCreateAuthTokenPrecedenceAndValidation(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte("ffffffffffffffffffffffffffffffff\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("ATUM_AUTH_SECRET_FILE", secret)
	t.Setenv("ATUM_AUTH_TOKEN", "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee")
	tok, src, err := LoadOrCreateAuthToken(dir)
	if err != nil || tok != "ffffffffffffffffffffffffffffffff" || src != "ATUM_AUTH_SECRET_FILE" {
		t.Fatalf("secret file should win: %q %q %v", tok, src, err)
	}

	t.Setenv("ATUM_AUTH_SECRET_FILE", "")
	tok, src, err = LoadOrCreateAuthToken(dir)
	if err != nil || tok != "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee" || src != "ATUM_AUTH_TOKEN" {
		t.Fatalf("env token should be used: %q %q %v", tok, src, err)
	}

	t.Setenv("ATUM_AUTH_TOKEN", "short")
	if _, _, err := LoadOrCreateAuthToken(dir); err == nil {
		t.Fatal("short token must be rejected")
	}

	t.Setenv("ATUM_AUTH_TOKEN", "")
	t.Setenv("ATUM_AUTH_SECRET_FILE", filepath.Join(dir, "missing"))
	if _, _, err := LoadOrCreateAuthToken(dir); err == nil {
		t.Fatal("missing secret file must be an error, not a silent fallback")
	}
}
