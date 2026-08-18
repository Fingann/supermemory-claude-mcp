package scope

import (
	"errors"
	"strings"
	"testing"
)

// testShared is the allowlist used across tests: one world-readable tag with a
// single writer, one restricted-read tag.
func testShared() []SharedTag {
	return []SharedTag{
		{
			Alias:       "platform-shared",
			Tag:         "platform:shared",
			Read:        AccessList{All: true},
			Write:       AccessList{Users: []string{"sondre"}},
			Description: "team-wide platform knowledge",
		},
		{
			Alias: "team-secrets",
			Tag:   "team:secrets",
			Read:  AccessList{Users: []string{"alice"}},
			Write: AccessList{Users: []string{"alice"}},
		},
	}
}

func mustScope(t *testing.T, userID string) Scope {
	t.Helper()
	s, err := New(userID, testShared())
	if err != nil {
		t.Fatalf("New(%q): %v", userID, err)
	}
	return s
}

func TestNew_RejectsInvalidUserIDs(t *testing.T) {
	for _, id := range []string{
		"",                      // empty
		"a:b",                   // delimiter would break the tag structure
		"user with space",       // whitespace
		"auth0|abc123",          // provider-shaped but unusable in a tag
		"user@example.com",      // ditto
		strings.Repeat("a", 65), // beyond the 64-char identity budget
	} {
		if _, err := New(id, nil); err == nil {
			t.Errorf("New(%q): expected error", id)
		}
	}
	for name, id := range map[string]string{
		"entra oid GUID":     "2f0e8a4c-9d31-4b7a-8f6e-1c2d3e4f5a6b",
		"entra sub":          "AAAAAAAAAAAAAAAAAAAAAHVzZXItc3ViamVjdC1pZA",
		"mixed case subject": "Sondre",
		"at the 64 cap":      strings.Repeat("a", 64),
	} {
		if _, err := New(id, nil); err != nil {
			t.Errorf("New(%s = %q): unexpected error: %v", name, id, err)
		}
	}
}

// TestNew_IdentityCaseIsSignificant: identities arrive verbatim from an identity
// provider, where subject values are case-sensitive. Folding case here would
// merge two distinct users into one namespace — a cross-user data leak, so the
// namespaces must stay disjoint in both directions.
func TestNew_IdentityCaseIsSignificant(t *testing.T) {
	lower := mustScope(t, "casesubject")
	upper := mustScope(t, "CaseSubject")

	lowerTag, _, err := lower.Resolve("notes", Read)
	if err != nil {
		t.Fatalf("Resolve for the lowercase identity: %v", err)
	}
	upperTag, _, err := upper.Resolve("notes", Read)
	if err != nil {
		t.Fatalf("Resolve for the mixed-case identity: %v", err)
	}
	if lowerTag == upperTag {
		t.Fatalf("two identities differing only in case resolved to the same tag %q", lowerTag)
	}
	if lower.Allowed(upperTag) || upper.Allowed(lowerTag) {
		t.Fatal("case-different identities must not be able to read each other's tags")
	}
	if lower.Owns(upperTag) || upper.Owns(lowerTag) {
		t.Fatal("case-different identities must not own each other's tags")
	}
}

// TestResolve_Corpus is the design doc §9.2 table: every tricky supplied value
// is either rejected or lands safely inside the caller's own namespace.
func TestResolve_Corpus(t *testing.T) {
	s := mustScope(t, "sondre")
	tests := []struct {
		name      string
		supplied  string
		perm      Permission
		wantTag   string
		wantShare bool
		wantErr   error
	}{
		{name: "empty maps to default", supplied: "", perm: Read, wantTag: "user:sondre:default"},
		{name: "plain tag prefixed", supplied: "repo_a", perm: Write, wantTag: "user:sondre:repo_a"},
		{name: "colon injection rejected", supplied: "a:b", perm: Read, wantErr: ErrInvalidTag},
		{name: "smuggled full tag rejected", supplied: "user:alice:x", perm: Read, wantErr: ErrInvalidTag},
		{name: "unicode rejected", supplied: "héllo", perm: Read, wantErr: ErrInvalidTag},
		{name: "over 60 chars rejected", supplied: strings.Repeat("a", 61), perm: Read, wantErr: ErrInvalidTag},
		{name: "60 chars accepted", supplied: strings.Repeat("a", 60), perm: Read, wantTag: "user:sondre:" + strings.Repeat("a", 60)},
		{name: "whitespace rejected", supplied: " repo", perm: Read, wantErr: ErrInvalidTag},
		{name: "shared read allowed", supplied: "platform-shared", perm: Read, wantTag: "platform:shared", wantShare: true},
		{name: "shared write allowed for writer", supplied: "platform-shared", perm: Write, wantTag: "platform:shared", wantShare: true},
		{name: "shared read denied", supplied: "team-secrets", perm: Read, wantErr: ErrSharedReadDenied},
		{name: "shared write denied is not a fallthrough", supplied: "team-secrets", perm: Write, wantErr: ErrSharedWriteDenied},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tag, sharedHit, err := s.Resolve(tt.supplied, tt.perm)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Resolve(%q) error = %v, want %v", tt.supplied, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Resolve(%q): unexpected error: %v", tt.supplied, err)
			}
			if tag != tt.wantTag || sharedHit != tt.wantShare {
				t.Fatalf("Resolve(%q) = (%q, %v), want (%q, %v)", tt.supplied, tag, sharedHit, tt.wantTag, tt.wantShare)
			}
		})
	}
}

func TestResolve_SharedWriteDeniedForNonWriter(t *testing.T) {
	s := mustScope(t, "alice")
	if _, _, err := s.Resolve("platform-shared", Write); !errors.Is(err, ErrSharedWriteDenied) {
		t.Fatalf("expected ErrSharedWriteDenied, got %v", err)
	}
	if tag, sharedHit, err := s.Resolve("platform-shared", Read); err != nil || tag != "platform:shared" || !sharedHit {
		t.Fatalf("read must still work: (%q, %v, %v)", tag, sharedHit, err)
	}
}

// TestResolve_LengthBudget: an identity and a project name that are each
// individually valid can still overflow upstream's containerTag limit together,
// so Resolve must enforce the final length explicitly rather than trusting the
// two regexes. The budget shrinks as the identity grows, which is the practical
// consequence of choosing a long OIDC claim (see userIDRe).
func TestResolve_LengthBudget(t *testing.T) {
	tests := []struct {
		name       string
		userID     string
		maxProject int // longest project that still fits
	}{
		{name: "entra oid GUID", userID: "2f0e8a4c-9d31-4b7a-8f6e-1c2d3e4f5a6b", maxProject: 58},
		{name: "entra sub", userID: strings.Repeat("s", 43), maxProject: 51},
		{name: "at the identity cap", userID: strings.Repeat("u", 64), maxProject: 30},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := mustScope(t, tt.userID)

			tag, _, err := s.Resolve(strings.Repeat("a", tt.maxProject), Read)
			if err != nil {
				t.Fatalf("a %d-char project must fit: %v", tt.maxProject, err)
			}
			if len(tag) != MaxFinalTagLen {
				t.Fatalf("expected a %d-char final tag, got %d (%q)", MaxFinalTagLen, len(tag), tag)
			}
			if _, _, err := s.Resolve(strings.Repeat("a", tt.maxProject+1), Read); !errors.Is(err, ErrInvalidTag) {
				t.Fatalf("one char over the budget must be rejected, got %v", err)
			}
		})
	}
}

// TestResolve_LengthErrorNamesTheLimit: the operator-facing half of the bound.
// An LLM (or a human reading the audit log) has to be able to tell a too-long
// project apart from a charset rejection, so the message states the limit.
func TestResolve_LengthErrorNamesTheLimit(t *testing.T) {
	s := mustScope(t, strings.Repeat("u", 64))
	_, _, err := s.Resolve(strings.Repeat("a", 60), Read)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "100") {
		t.Fatalf("error should cite the %d-char limit, got %v", MaxFinalTagLen, err)
	}
}

func TestAllowed(t *testing.T) {
	s := mustScope(t, "sondre")
	tests := []struct {
		tag  string
		want bool
	}{
		{"user:sondre:repo_a", true},
		{"user:sondre:default", true},
		{"user:alice:repo_a", false},
		{"user:sondre", false},         // no trailing segment — not the same namespace
		{"user:sondrex:repo_a", false}, // prefix must match on the full id segment
		{"platform:shared", true},      // shared, read: all
		{"team:secrets", false},        // shared, read restricted to alice
		{"unrelated", false},
	}
	for _, tt := range tests {
		if got := s.Allowed(tt.tag); got != tt.want {
			t.Errorf("Allowed(%q) = %v, want %v", tt.tag, got, tt.want)
		}
	}
}

func TestAllowedFor_WritePermission(t *testing.T) {
	// sondre may write platform:shared; alice may only read it.
	for _, tt := range []struct {
		user string
		tag  string
		perm Permission
		want bool
	}{
		{"sondre", "user:sondre:repo_a", Write, true},
		{"sondre", "platform:shared", Write, true},
		{"alice", "platform:shared", Write, false},
		{"alice", "platform:shared", Read, true},
		{"alice", "team:secrets", Write, true},
		{"sondre", "team:secrets", Write, false},
		{"sondre", "user:alice:repo_a", Write, false},
	} {
		s := mustScope(t, tt.user)
		if got := s.AllowedFor(tt.tag, tt.perm); got != tt.want {
			t.Errorf("user %s: AllowedFor(%q, %v) = %v, want %v", tt.user, tt.tag, tt.perm, got, tt.want)
		}
	}
}

func TestDisplay(t *testing.T) {
	s := mustScope(t, "sondre")
	tests := []struct{ in, want string }{
		{"user:sondre:repo_a", "repo_a"},
		{"platform:shared", "platform-shared"},
		{"user:alice:repo_a", "user:alice:repo_a"}, // never in filtered output; returned as-is
	}
	for _, tt := range tests {
		if got := s.Display(tt.in); got != tt.want {
			t.Errorf("Display(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestPassthrough_ResolveIsVerbatim: the passthrough contract is that the
// supplied string IS the upstream tag — including tags shaped like this
// gateway's own `user:<id>:<tag>` output, which passthrough exists to address.
func TestPassthrough_ResolveIsVerbatim(t *testing.T) {
	s := NewPassthrough("sondre")
	if !s.Passthrough() {
		t.Fatal("NewPassthrough must report Passthrough() == true")
	}
	tests := []struct {
		name     string
		supplied string
		wantTag  string
		wantErr  error
	}{
		{name: "empty maps to default", supplied: "", wantTag: defaultTag},
		{name: "plain tag verbatim", supplied: "repo_a", wantTag: "repo_a"},
		{name: "colon tag verbatim", supplied: "team:x", wantTag: "team:x"},
		{name: "gateway-shaped tag verbatim", supplied: "user:alice:repo_a", wantTag: "user:alice:repo_a"},
		{name: "dot tag verbatim", supplied: "docs.v2", wantTag: "docs.v2"},
		{name: "100 chars accepted", supplied: strings.Repeat("a", 100), wantTag: strings.Repeat("a", 100)},
		{name: "over 100 chars rejected", supplied: strings.Repeat("a", 101), wantErr: ErrInvalidTag},
		{name: "whitespace rejected", supplied: "team x", wantErr: ErrInvalidTag},
		{name: "leading space rejected", supplied: " repo", wantErr: ErrInvalidTag},
		{name: "unicode rejected", supplied: "héllo", wantErr: ErrInvalidTag},
		{name: "nul rejected", supplied: "a\x00b", wantErr: ErrInvalidTag},
		{name: "slash rejected", supplied: "a/b", wantErr: ErrInvalidTag},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, p := range []Permission{Read, Write} {
				tag, sharedHit, err := s.Resolve(tt.supplied, p)
				if tt.wantErr != nil {
					if !errors.Is(err, tt.wantErr) {
						t.Fatalf("Resolve(%q, %v) error = %v, want %v", tt.supplied, p, err, tt.wantErr)
					}
					continue
				}
				if err != nil {
					t.Fatalf("Resolve(%q, %v): unexpected error: %v", tt.supplied, p, err)
				}
				if tag != tt.wantTag || sharedHit {
					t.Fatalf("Resolve(%q, %v) = (%q, %v), want (%q, false)", tt.supplied, p, tag, sharedHit, tt.wantTag)
				}
			}
		})
	}
}

// TestPassthrough_EverythingVisibleAndUnrewritten: with no namespacing there is
// nothing to filter and nothing to translate, and an empty audit-only UserID
// must not turn Display into a "user::" prefix stripper.
func TestPassthrough_EverythingVisibleAndUnrewritten(t *testing.T) {
	for _, userID := range []string{"sondre", ""} {
		s := NewPassthrough(userID)
		for _, tag := range []string{"user:alice:repo_a", "platform:shared", "untagged", "user::odd", ""} {
			if !s.Allowed(tag) || !s.AllowedFor(tag, Write) {
				t.Errorf("user %q: tag %q must be visible and writable in passthrough", userID, tag)
			}
			if got := s.Display(tag); got != tag {
				t.Errorf("user %q: Display(%q) = %q, want the tag unchanged", userID, tag, got)
			}
		}
	}
}

// TestOwns: personal-namespace membership, including the passthrough guard —
// a passthrough Scope can carry a real UserID (audit metadata), and an
// unguarded prefix check would claim gateway-written tags as "owned" in a mode
// that has no ownership.
func TestOwns(t *testing.T) {
	s := mustScope(t, "sondre")
	tests := []struct {
		tag  string
		want bool
	}{
		{"user:sondre:repo_a", true},
		{"user:sondre:default", true},
		{"user:alice:repo_a", false},
		{"platform:shared", false},
		{"default", false},
	}
	for _, tt := range tests {
		if got := s.Owns(tt.tag); got != tt.want {
			t.Errorf("Owns(%q) = %v, want %v", tt.tag, got, tt.want)
		}
	}

	p := NewPassthrough("sondre")
	for _, tag := range []string{"user:sondre:repo_a", "default"} {
		if p.Owns(tag) {
			t.Errorf("passthrough Owns(%q) must be false", tag)
		}
	}
}

// TestReadableShared: the narrowed view carries alias, tag, description, and a
// precomputed Writable, includes only tags the user may read, and is empty in
// passthrough.
func TestReadableShared(t *testing.T) {
	sondre := mustScope(t, "sondre").ReadableShared()
	if len(sondre) != 1 {
		t.Fatalf("sondre must see exactly platform-shared (team-secrets is unreadable), got %+v", sondre)
	}
	want := SharedView{Alias: "platform-shared", Tag: "platform:shared", Description: "team-wide platform knowledge", Writable: true}
	if sondre[0] != want {
		t.Fatalf("ReadableShared()[0] = %+v, want %+v", sondre[0], want)
	}

	alice := mustScope(t, "alice").ReadableShared()
	if len(alice) != 2 {
		t.Fatalf("alice must see both shared tags, got %+v", alice)
	}
	if alice[0].Writable {
		t.Fatalf("alice must be read-only on platform-shared: %+v", alice[0])
	}
	if !alice[1].Writable || alice[1].Alias != "team-secrets" {
		t.Fatalf("alice must be a writer on team-secrets: %+v", alice[1])
	}

	if got := NewPassthrough("sondre").ReadableShared(); got != nil {
		t.Fatalf("passthrough ReadableShared must be empty, got %+v", got)
	}
}

// TestNew_IsNotPassthrough: the enforced constructor must never produce a Scope
// that skips the checks — the zero value of the flag is the safe one.
func TestNew_IsNotPassthrough(t *testing.T) {
	if mustScope(t, "sondre").Passthrough() {
		t.Fatal("New must produce an enforcing Scope")
	}
	if (Scope{}).Passthrough() {
		t.Fatal("the zero Scope must enforce, not pass through")
	}
}

func TestValidateShared(t *testing.T) {
	valid := SharedTag{Alias: "ok", Tag: "team:ok", Read: AccessList{All: true}}
	tests := []struct {
		name    string
		tags    []SharedTag
		wantSub string // substring the error must carry (index/field), "" = no error
	}{
		{name: "valid", tags: []SharedTag{valid}},
		{name: "alias with colon", tags: []SharedTag{{Alias: "a:b", Tag: "team:x"}}, wantSub: "alias"},
		{name: "alias too long", tags: []SharedTag{{Alias: strings.Repeat("a", 61), Tag: "t"}}, wantSub: "alias"},
		{name: "duplicate alias", tags: []SharedTag{valid, {Alias: "ok", Tag: "team:ok2"}}, wantSub: "duplicate"},
		{name: "tag bad charset", tags: []SharedTag{{Alias: "ok", Tag: "team ok"}}, wantSub: "tag"},
		{name: "tag with user prefix", tags: []SharedTag{{Alias: "ok", Tag: "user:sondre:leak"}}, wantSub: "user:"},
		{name: "alias with repo prefix", tags: []SharedTag{{Alias: "repo_infrastructure", Tag: "team:infra", Read: AccessList{All: true}}}, wantSub: "repo_"},
		{name: "bad user id in acl", tags: []SharedTag{{Alias: "ok", Tag: "team:ok", Write: AccessList{Users: []string{"Bad:Id"}}}}, wantSub: "user id"},
		{name: "description too long", tags: []SharedTag{{Alias: "ok", Tag: "team:ok", Description: strings.Repeat("d", 501)}}, wantSub: "description"},
		{name: "description at cap", tags: []SharedTag{{Alias: "ok", Tag: "team:ok", Read: AccessList{All: true}, Description: strings.Repeat("d", 500)}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateShared(tt.tags)
			if tt.wantSub == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantSub) {
				t.Fatalf("expected error containing %q, got %v", tt.wantSub, err)
			}
		})
	}
}

// FuzzResolve asserts the core isolation invariant: for ANY supplied string,
// a non-error resolution is either the caller's own `user:<id>:` namespace or
// an allowlisted shared upstream tag — and never exceeds upstream's length
// limit. Cross-user access is impossible by construction, not by filtering.
func FuzzResolve(f *testing.F) {
	for _, seed := range []string{
		"", "repo_a", "a:b", "user:alice:x", "user:", ":", "héllo", "\x00",
		strings.Repeat("a", 61), "platform-shared", "team-secrets", "default",
		"user:sondre:repo_a", "USER:SONDRE:X", "-", "_",
	} {
		f.Add(seed)
	}
	shared := testShared()
	scopes := []Scope{}
	// The last two are SSO-shaped identities: a mixed-case subject and one at the
	// length cap, where the tag budget is tightest. The namespace-escape and
	// length invariants below have to hold for those too, not just for short
	// static-token user IDs.
	for _, uid := range []string{"sondre", "alice", "MixedCaseSubject", strings.Repeat("u", 64)} {
		s, err := New(uid, shared)
		if err != nil {
			f.Fatal(err)
		}
		scopes = append(scopes, s)
	}
	allowlisted := map[string]bool{"platform:shared": true, "team:secrets": true}

	f.Fuzz(func(t *testing.T, supplied string) {
		for _, s := range scopes {
			if s.Passthrough() {
				t.Fatalf("user %s: New must never build a passthrough Scope", s.UserID)
			}
			for _, p := range []Permission{Read, Write} {
				tag, sharedHit, err := s.Resolve(supplied, p)
				if err != nil {
					continue
				}
				if len(tag) > 100 {
					t.Fatalf("user %s: Resolve(%q) produced over-long tag %q", s.UserID, supplied, tag)
				}
				if sharedHit {
					if !allowlisted[tag] {
						t.Fatalf("user %s: Resolve(%q) shared hit outside allowlist: %q", s.UserID, supplied, tag)
					}
					continue
				}
				if !strings.HasPrefix(tag, "user:"+s.UserID+":") {
					t.Fatalf("user %s: Resolve(%q) escaped own namespace: %q", s.UserID, supplied, tag)
				}
				rest := strings.TrimPrefix(tag, "user:"+s.UserID+":")
				if strings.Contains(rest, ":") {
					t.Fatalf("user %s: Resolve(%q) allowed a delimiter into the suffix: %q", s.UserID, supplied, tag)
				}
			}
		}
	})
}

// FuzzResolvePassthrough is the passthrough counterpart to FuzzResolve. Where
// the enforced invariant is "never leaves the caller's namespace", the
// passthrough invariant is "never invents a tag": for ANY input, Resolve either
// rejects it or returns exactly what was supplied — with the single documented
// exception of empty, which becomes "default" so upstream's required
// containerTag fields are never sent blank.
func FuzzResolvePassthrough(f *testing.F) {
	for _, seed := range []string{
		"", "repo_a", "a:b", "user:alice:x", "user:", ":", "héllo", "\x00",
		strings.Repeat("a", 101), "platform:shared", "default", "docs.v2",
		" leading", "trailing ", "a/b", "-", "_", ".",
	} {
		f.Add(seed)
	}
	scopes := []Scope{NewPassthrough("sondre"), NewPassthrough("")}

	f.Fuzz(func(t *testing.T, supplied string) {
		want := supplied
		if want == "" {
			want = "default"
		}
		for _, s := range scopes {
			for _, p := range []Permission{Read, Write} {
				tag, sharedHit, err := s.Resolve(supplied, p)
				if err != nil {
					continue
				}
				if tag != want {
					t.Fatalf("Resolve(%q) = %q, want the supplied tag %q verbatim", supplied, tag, want)
				}
				if sharedHit {
					t.Fatalf("Resolve(%q) reported a shared hit: passthrough has no allowlist", supplied)
				}
				if len(tag) > MaxFinalTagLen {
					t.Fatalf("Resolve(%q) produced an over-long tag (%d chars)", supplied, len(tag))
				}
			}
		}
	})
}
