package security

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MinAuthTokenLen is the shortest accepted API token (hex of 16 random bytes).
const MinAuthTokenLen = 32

// AuthTokenFileName is the token file created in the data directory when no
// token is supplied by the environment.
const AuthTokenFileName = "auth_token"

// LoadOrCreateAuthToken resolves the API bearer token. Precedence:
// ATUM_AUTH_SECRET_FILE (path to a file holding the token), ATUM_AUTH_TOKEN,
// then <dataDir>/auth_token, which is generated with mode 0600 on first use.
// The returned source describes where the token came from and never contains
// the token itself.
func LoadOrCreateAuthToken(dataDir string) (token, source string, err error) {
	if path := os.Getenv("ATUM_AUTH_SECRET_FILE"); path != "" {
		token, err := readToken(path)
		return token, "ATUM_AUTH_SECRET_FILE", err
	}
	if v := os.Getenv("ATUM_AUTH_TOKEN"); v != "" {
		token := strings.TrimSpace(v)
		if len(token) < MinAuthTokenLen {
			return "", "", fmt.Errorf("ATUM_AUTH_TOKEN must be at least %d characters", MinAuthTokenLen)
		}
		return token, "ATUM_AUTH_TOKEN", nil
	}

	path := filepath.Join(dataDir, AuthTokenFileName)
	token, err = readToken(path)
	if err == nil {
		return token, path, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", "", err
	}

	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("generate auth token: %w", err)
	}
	token = hex.EncodeToString(buf)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", "", fmt.Errorf("create auth token file: %w", err)
	}
	if _, err := f.WriteString(token + "\n"); err != nil {
		f.Close()
		return "", "", fmt.Errorf("write auth token file: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", "", fmt.Errorf("write auth token file: %w", err)
	}
	return token, path + " (generated)", nil
}

func readToken(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	if len(token) < MinAuthTokenLen {
		return "", fmt.Errorf("auth token in %s must be at least %d characters", path, MinAuthTokenLen)
	}
	return token, nil
}
