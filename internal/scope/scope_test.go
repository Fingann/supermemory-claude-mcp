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
			Alias: "platform-shared",
			Tag:   "platform:shared",
			Read:  AccessList{All: true},
			Write: AccessList{Users: []string{"sondre"}},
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
		"Sondre",                // uppercase (must be pre-normalized)
		"a:b",                   // delimiter would break the tag structure
		"user with space",       // whitespace
		strings.Repeat("a", 37), // beyond the 36-char (Entra oid GUID) budget
	} {
		if _, err := New(id, nil); err == nil {
			t.Errorf("New(%q): expected error", id)
		}
	}
	// A 36-char Entra oid GUID must be a valid user ID as-is.
	if _, err := New("2f0e8a4c-9d31-4b7a-8f6e-1c2d3e4f5a6b", nil); err != nil {
		t.Errorf("New(oid GUID): unexpected error: %v", err)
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

// TestResolve_LengthBudget: a max-length user ID (36, the Entra oid size) plus
// a max-length supplied tag exceeds upstream's 100-char containerTag limit
// (5+36+1+60 = 102), so Resolve must enforce the final-tag length explicitly.
func TestResolve_LengthBudget(t *testing.T) {
	longUser := strings.Repeat("u", 36)
	s := mustScope(t, longUser)
	if _, _, err := s.Resolve(strings.Repeat("a", 60), Read); !errors.Is(err, ErrInvalidTag) {
		t.Fatalf("expected ErrInvalidTag for a 102-char final tag, got %v", err)
	}
	// 58 supplied chars fit exactly: 5+36+1+58 = 100.
	tag, _, err := s.Resolve(strings.Repeat("a", 58), Read)
	if err != nil || len(tag) != 100 {
		t.Fatalf("expected a 100-char final tag, got len=%d err=%v", len(tag), err)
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
		{name: "bad user id in acl", tags: []SharedTag{{Alias: "ok", Tag: "team:ok", Write: AccessList{Users: []string{"Bad:Id"}}}}, wantSub: "user id"},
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
	for _, uid := range []string{"sondre", "alice"} {
		s, err := New(uid, shared)
		if err != nil {
			f.Fatal(err)
		}
		scopes = append(scopes, s)
	}
	allowlisted := map[string]bool{"platform:shared": true, "team:secrets": true}

	f.Fuzz(func(t *testing.T, supplied string) {
		for _, s := range scopes {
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
