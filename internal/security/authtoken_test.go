package security

import (
	"encoding/json"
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

// Vaults written before the iteration count was stored (100k) still open,
// and are re-keyed to the current count with a fresh salt on the next save.
func TestVaultLegacyUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v.enc")
	legacy := &Vault{path: path, salt: make([]byte, saltSize), iters: legacyIterations, data: map[string]map[string]string{"x": {"k": "v"}}}
	legacy.key = deriveKey("pw", legacy.salt, legacyIterations)
	if err := legacy.Save(); err != nil {
		t.Fatal(err)
	}
	// Simulate an old file: no iterations field.
	raw, _ := os.ReadFile(path)
	var vf map[string]any
	json.Unmarshal(raw, &vf)
	delete(vf, "iterations")
	raw, _ = json.Marshal(vf)
	os.WriteFile(path, raw, 0o600)

	v, err := OpenVault(path, "pw")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := v.Get("x", "k"); got != "v" || v.iters != pbkdf2Iterations {
		t.Fatalf("value %q iters %d", got, v.iters)
	}
	if err := v.Save(); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	json.Unmarshal(raw, &vf)
	if vf["iterations"].(float64) != pbkdf2Iterations {
		t.Fatalf("saved iterations %v", vf["iterations"])
	}
	if _, err := OpenVault(path, "wrong"); err == nil {
		t.Fatal("wrong password must fail")
	}
	again, err := OpenVault(path, "pw")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := again.Get("x", "k"); got != "v" {
		t.Fatalf("after upgrade: %q", got)
	}
}
