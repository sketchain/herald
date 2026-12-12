// Package registry implements the multi-agent status registry: projects,
// threads, todos and the permission rules between the three caller kinds.
package registry

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Kind is the type of caller behind a Bearer token.
type Kind int

const (
	// KindMain is the main thread, authenticated through OAuth. Full access.
	KindMain Kind = iota + 1
	// KindProject holds a project token: may only open threads in its project.
	KindProject
	// KindThread holds a thread token: may only read and write its own thread.
	KindThread
)

func (k Kind) String() string {
	switch k {
	case KindMain:
		return "main"
	case KindProject:
		return "project"
	case KindThread:
		return "thread"
	default:
		return "unknown"
	}
}

// Identity is the authenticated caller of a request.
type Identity struct {
	Kind        Kind
	ClientID    string // main thread: OAuth client_id
	ClientName  string // main thread: OAuth client display name ("claude.ai", "iOS")
	ProjectID   string // project and thread tokens
	ProjectName string // project and thread tokens
	ThreadID    string // thread tokens
}

// Actor is the identity as recorded in change events and as the latest
// modifier of projects and threads: main:<client name>, project:<name> or
// thread:<id>.
func (id *Identity) Actor() string {
	switch id.Kind {
	case KindProject:
		return "project:" + id.ProjectName
	case KindThread:
		return "thread:" + id.ThreadID
	default:
		if id.ClientName == "" {
			return "main"
		}
		return "main:" + id.ClientName
	}
}

// UserClientName is the OAuth client name of the Litmus-iOS app. Changes made
// through it are made by the repository owner by hand, and are flagged as
// such to every reader.
const UserClientName = "iOS"

// IsUserActor reports whether an actor is the owner editing on iOS.
func IsUserActor(actor string) bool {
	client, ok := strings.CutPrefix(actor, "main:")
	return ok && strings.EqualFold(client, UserClientName)
}

// Token prefixes distinguish token types without a lookup.
const (
	ProjectTokenPrefix = "pt_"
	ThreadTokenPrefix  = "tt_"
)

// tokenEntropyBytes is the amount of randomness in each token.
const tokenEntropyBytes = 32

// ErrUnknownToken is returned when a registry token matches nothing.
var ErrUnknownToken = errors.New("unknown token")

// IsRegistryToken reports whether the bearer value looks like a project or thread token.
func IsRegistryToken(token string) bool {
	return strings.HasPrefix(token, ProjectTokenPrefix) || strings.HasPrefix(token, ThreadTokenPrefix)
}

// newToken returns a fresh token with the given prefix and its storage hash.
func newToken(prefix string) (plain, hash string) {
	b := make([]byte, tokenEntropyBytes)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error on supported platforms
	plain = prefix + base64.RawURLEncoding.EncodeToString(b)
	return plain, HashToken(plain)
}

// HashToken returns the SHA-256 hex digest under which a token is stored.
func HashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// newID returns a short random identifier with the given prefix.
func newID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error on supported platforms
	return fmt.Sprintf("%s%x", prefix, b)
}

type ctxKey struct{}

// WithIdentity stores the caller identity in ctx.
func WithIdentity(ctx context.Context, id *Identity) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// IdentityFrom returns the caller identity stored in ctx, if any.
func IdentityFrom(ctx context.Context) (*Identity, bool) {
	id, ok := ctx.Value(ctxKey{}).(*Identity)
	return id, ok && id != nil
}
