package auth

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

// SecretFileName is the file in the config directory holding a client's
// secret: secret.<client id>.
func SecretFileName(clientID string) string {
	return "secret." + clientID
}

// LoadOrCreateSecret reads the client's secret from configDir/secret.<id>, or
// generates and persists a new 256-bit hex-encoded secret if the file is
// missing or empty.
func LoadOrCreateSecret(configDir, clientID string) (string, error) {
	path := filepath.Join(configDir, SecretFileName(clientID))

	data, err := os.ReadFile(path) //nolint:gosec // path built from configDir + validated client id
	if err == nil && len(data) > 0 {
		return string(data), nil
	}

	return RotateSecret(configDir, clientID)
}

// RotateSecret generates a new secret for the client, replacing the existing
// one. Every token issued to that client is invalidated when the secret changes.
func RotateSecret(configDir, clientID string) (string, error) {
	path := filepath.Join(configDir, SecretFileName(clientID))

	secret, err := generateSecret()
	if err != nil {
		return "", err
	}

	if err := writeSecret(configDir, path, secret); err != nil {
		return "", err
	}

	return secret, nil
}

func generateSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate secret: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func writeSecret(configDir, path, secret string) error {
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	if err := os.WriteFile(path, []byte(secret), 0600); err != nil {
		return fmt.Errorf("write secret: %w", err)
	}
	return nil
}
