// Package scope implements the tag-namespacing rules from
// docs/supermemory-tag-enforcement-design.md: in an enforced Scope (New),
// every container tag that reaches the upstream supermemory-server either
// embeds the authenticated user's identity (`user:<id>:<tag>`) or is taken
// verbatim from the static shared-tag allowlist — there is no pass-through
// path out of an enforced Scope. Pass-through is a separate, explicitly
// constructed Scope (NewPassthrough), reachable only when the operator sets
// SCOPE_MODE=passthrough; it provides no isolation at all. The package is pure
// — no HTTP, no generated-client types — so the whole isolation argument is
// testable in isolation (see the fuzz tests).
package scope

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var (
	// ErrInvalidTag marks a supplied tag that failed validation (charset,
	// length, or a final tag exceeding the upstream limit).
	ErrInvalidTag = errors.New("invalid tag")
	// ErrSharedWriteDenied marks a write to a shared tag the user may only read.
	ErrSharedWriteDenied = errors.New("no write access to shared tag")
	// ErrSharedReadDenied marks a read of a shared tag the user may not read.
	// (An alias match is authoritative: it never silently falls through to the
	// user's personal namespace, which would shadow the alias and hide the
	// misconfiguration.)
	ErrSharedReadDenied = errors.New("no read access to shared tag")
)

// Mode selects how a supplied project name becomes an upstream container tag.
// It is spelled exactly once in the codebase and carried by value from config
// (SCOPE_MODE) through tools.Deps into the Scope constructors, so the mode can
// never be represented two subtly different ways.
type Mode string

// The tag-resolution modes. ModeEnforced is the isolation contract this
// package was built for; ModePassthrough addresses upstream tags verbatim and
// is only reachable when the operator sets SCOPE_MODE=passthrough.
const (
	ModeEnforced    Mode = "enforced"
	ModePassthrough Mode = "passthrough"
)

// Permission is the access class a Resolve call needs on the resolved tag:
// Read for search/list/profile/get, Write for add/update/delete.
type Permission uint8

// The permission classes checked against a shared tag's access lists.
const (
	Read Permission = iota
	Write
)

const (
	// defaultTag is what an empty supplied tag maps to (design doc §3.1).
	defaultTag = "default"
	// userPrefix starts every personal final tag; banned in shared upstream tags.
	userPrefix = "user:"
	// MaxFinalTagLen is supermemory's containerTag length limit. Checked
	// explicitly in Resolve because the regex arithmetic alone does not
	// guarantee it: an identity and a project name that are each individually
	// valid can still overflow together (5 + 64 + 1 + 60 = 130 > 100). Exported
	// so operator-facing messages elsewhere can cite the real bound instead of
	// repeating the number.
	MaxFinalTagLen = 100
)

var (
	// suppliedTagRe validates client-supplied tags and shared aliases. `:` is
	// forbidden so the `user:<id>:<tag>` structure is unambiguous — this is the
	// anti-prefix-smuggling rule (design doc §3.1); do not relax it.
	suppliedTagRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,60}$`)
	// userIDRe validates the authenticated user ID used in the prefix. Under
	// AUTH_MODE=sso this value is whatever claim the operator configured, taken
	// verbatim from the identity provider, so it must accept realistic subject
	// values: an Entra `oid` is a 36-char GUID, but a `sub` is commonly ~43
	// characters of MIXED-CASE base64url.
	//
	// Case is significant and identities are NEVER normalized. Folding case
	// would map two distinct subjects (`aB…` and `Ab…` are different users at
	// the provider) onto one namespace — a cross-user data leak, which is the
	// exact failure this package exists to prevent.
	//
	// 64 covers those values while leaving a workable project budget: `user:`
	// (5) + 64 + `:` (1) = 70, so 30 characters remain for the project name
	// inside MaxFinalTagLen. `:` stays banned — that is the anti-prefix-
	// smuggling rule, not a charset preference.
	userIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	// passthroughTagRe validates a tag that will be sent upstream verbatim. It
	// is a deliberate superset of suppliedTagRe: passthrough addresses
	// PRE-EXISTING upstream tags, including ones this gateway itself wrote
	// (`user:<id>:<tag>`), so `:` and `.` must be expressible. The `:` ban only
	// ever protected the prefixing scheme, which is not in play here. Note the
	// generated client documents containerTag as "alphanumeric with hyphens,
	// underscores, and dots only" (client.gen.go:703) — no colon — but enforced
	// mode already sends `user:x:y` into that same field and upstream
	// demonstrably accepts it; allowing `:` rests on that empirical fact, not
	// on the spec text. Whitespace and unicode stay rejected, and the cap is
	// upstream's own containerTag limit.
	passthroughTagRe = regexp.MustCompile(`^[a-zA-Z0-9:_.-]{1,100}$`)
)

// Scope is one authenticated user's tag-resolution context: their identity
// prefix plus the deploy-time shared-tag allowlist. Construct via New; the
// shared list must already have passed ValidateShared (done at config load).
type Scope struct {
	// UserID is the verified caller identity embedded in every personal tag.
	// In a passthrough Scope it is audit-only metadata and may be empty.
	UserID string
	shared []SharedTag
	// passthrough disables namespacing entirely: supplied tags go upstream
	// verbatim and every tag is visible. Unexported so the only way into this
	// mode is NewPassthrough.
	passthrough bool
}

// New builds a Scope for the verified user ID, rejecting IDs outside the
// sanitized charset (`:` in particular would break the tag structure).
func New(userID string, shared []SharedTag) (Scope, error) {
	if !userIDRe.MatchString(userID) {
		return Scope{}, fmt.Errorf("user id %q must match %s", userID, userIDRe)
	}
	return Scope{UserID: userID, shared: shared}, nil
}

// NewPassthrough builds a Scope that performs NO isolation: supplied tags are
// sent upstream verbatim and every tag upstream returns is visible. It exists
// so the gateway can run as a plain single-tenant supermemory agent
// (SCOPE_MODE=passthrough); config refuses to pair it with an unauthenticated
// server in a way that would look like enforcement.
//
// userID is audit metadata only — it never enters a tag and is deliberately
// not validated, since under AUTH_MODE=none there is no identity to validate.
// Shared tags are not accepted: an alias means nothing when the real tag is
// already addressable.
func NewPassthrough(userID string) Scope {
	return Scope{UserID: userID, passthrough: true}
}

// Passthrough reports whether this Scope forgoes tag enforcement. Callers use
// it to skip the response-side filtering and ownership gates that only make
// sense when tags carry an identity.
func (s Scope) Passthrough() bool {
	return s.passthrough
}

// Resolve maps a client-supplied tag to the final upstream containerTag.
// Resolution order (design doc §7): a shared-alias match resolves to the
// allowlist's upstream tag after a permission check; anything else is
// validated and prefixed with the caller's identity. Empty maps to "default".
// There is no code path that returns client input unmodified.
func (s Scope) Resolve(supplied string, p Permission) (tag string, sharedHit bool, err error) {
	if supplied == "" {
		supplied = defaultTag
	}
	if s.passthrough {
		// Verbatim, after a charset/length check: upstream requires a
		// non-empty containerTag on several operations, so "" having already
		// become "default" above is load-bearing, not cosmetic.
		if !passthroughTagRe.MatchString(supplied) {
			return "", false, fmt.Errorf("tag %q must match %s: %w", supplied, passthroughTagRe, ErrInvalidTag)
		}
		return supplied, false, nil
	}
	for _, st := range s.shared {
		if st.Alias != supplied {
			continue
		}
		switch p {
		case Write:
			if !st.Write.Allows(s.UserID) {
				return "", false, fmt.Errorf("shared tag %q: %w", supplied, ErrSharedWriteDenied)
			}
		default:
			if !st.Read.Allows(s.UserID) {
				return "", false, fmt.Errorf("shared tag %q: %w", supplied, ErrSharedReadDenied)
			}
		}
		return st.Tag, true, nil
	}
	if !suppliedTagRe.MatchString(supplied) {
		return "", false, fmt.Errorf("tag %q must match %s: %w", supplied, suppliedTagRe, ErrInvalidTag)
	}
	final := userPrefix + s.UserID + ":" + supplied
	if len(final) > MaxFinalTagLen {
		return "", false, fmt.Errorf("tag %q: final tag %q exceeds %d chars: %w",
			supplied, final, MaxFinalTagLen, ErrInvalidTag)
	}
	return final, false, nil
}

// Allowed reports whether a final tag returned by upstream is visible to this
// scope: the user's own namespace, or a shared tag they may read (design doc
// §6). List responses are filtered with this predicate before leaving the
// gateway.
func (s Scope) Allowed(finalTag string) bool {
	return s.AllowedFor(finalTag, Read)
}

// AllowedFor is Allowed with an explicit permission: by-ID mutations (e.g.
// document delete) must check Write against the owning tag, since a shared
// tag can be readable but not writable for this user. The user's own
// namespace always carries both permissions.
func (s Scope) AllowedFor(finalTag string, p Permission) bool {
	if s.passthrough {
		return true
	}
	if strings.HasPrefix(finalTag, userPrefix+s.UserID+":") {
		return true
	}
	for _, st := range s.shared {
		if st.Tag != finalTag {
			continue
		}
		if p == Write {
			return st.Write.Allows(s.UserID)
		}
		return st.Read.Allows(s.UserID)
	}
	return false
}

// Display maps a final upstream tag back to what the client should see: the
// user's own prefix is stripped, shared tags render as their alias. A tag that
// is neither (which Allowed-filtered output never contains) is returned as-is.
func (s Scope) Display(finalTag string) string {
	if s.passthrough {
		// Identity, and not merely for symmetry: a passthrough UserID may be
		// empty, which turns the prefix below into the nonsense "user::" and
		// would silently rewrite any upstream tag that happens to start with
		// it. Passthrough tags are already in client vocabulary regardless.
		return finalTag
	}
	if rest, ok := strings.CutPrefix(finalTag, userPrefix+s.UserID+":"); ok {
		return rest
	}
	for _, st := range s.shared {
		if st.Tag == finalTag {
			return st.Alias
		}
	}
	return finalTag
}

// Owns reports whether a final upstream tag lives in this user's personal
// namespace (`user:<id>:...`) — as opposed to a shared tag they can merely
// read. Callers use it to label buckets "personal" vs "shared".
func (s Scope) Owns(finalTag string) bool {
	if s.passthrough {
		// A passthrough Scope can carry a real UserID (audit metadata under
		// AUTH_MODE=api), but the mode has no ownership: gateway-written
		// `user:<id>:*` tags are just tags here, not this caller's namespace.
		return false
	}
	return strings.HasPrefix(finalTag, userPrefix+s.UserID+":")
}

// ReadableShared returns the shared allowlist entries this user may read, as
// narrowed SharedView values (Writable precomputed) so the internal access
// lists never leave the package. Empty in passthrough, which has no allowlist.
func (s Scope) ReadableShared() []SharedView {
	if s.passthrough {
		return nil
	}
	var out []SharedView
	for _, st := range s.shared {
		if !st.Read.Allows(s.UserID) {
			continue
		}
		out = append(out, SharedView{
			Alias:       st.Alias,
			Tag:         st.Tag,
			Description: st.Description,
			Writable:    st.Write.Allows(s.UserID),
		})
	}
	return out
}
