package store

import (
	"time"
)

// Store is the persistence interface for Litmus.
// Defined at the consumer side per Go conventions.
type Store interface {
	// OAuth tokens
	StoreToken(t *TokenRecord) error
	GetToken(tokenHash string) (*TokenRecord, error)
	RevokeToken(tokenHash string) error

	// OAuth authorization codes
	StoreAuthCode(c *AuthCodeRecord) error
	ConsumeAuthCode(codeHash string) (*AuthCodeRecord, error)

	// Maintenance
	Cleanup() error
	Close() error
}

// TokenRecord represents a persisted OAuth token.
type TokenRecord struct {
	TokenHash string
	TokenType string
	ClientID  string
	Scope     string
	ExpiresAt time.Time
	Revoked   bool
	CreatedAt time.Time
}

// AuthCodeRecord represents a persisted authorization code.
type AuthCodeRecord struct {
	CodeHash      string
	ClientID      string
	RedirectURI   string
	CodeChallenge string
	Scope         string
	ExpiresAt     time.Time
	Used          bool
	CreatedAt     time.Time
}
