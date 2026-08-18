package scope

import (
	"strings"
	"testing"
)

// TestSuppliedTagLenMatchesRegex is a drift guard, not a behaviour test:
// maxSuppliedTagLen restates suppliedTagRe's `{1,60}` as arithmetic for
// projectBudget. If someone widens the regex and forgets the constant,
// RepoProject would quietly truncate shorter than necessary; narrow it and
// RepoProject would emit names Resolve rejects.
func TestSuppliedTagLenMatchesRegex(t *testing.T) {
	if !suppliedTagRe.MatchString(strings.Repeat("a", maxSuppliedTagLen)) {
		t.Fatalf("suppliedTagRe must accept %d characters", maxSuppliedTagLen)
	}
	if suppliedTagRe.MatchString(strings.Repeat("a", maxSuppliedTagLen+1)) {
		t.Fatalf("suppliedTagRe must reject %d characters", maxSuppliedTagLen+1)
	}
}

// TestRepoProject_Corpus covers the derivation cases that matter in practice.
// The dotted directory is the load-bearing one: `next.js-app` is an ordinary
// name, and before sanitizing it every turn captured in such a repository
// failed tag validation.
func TestRepoProject_Corpus(t *testing.T) {
	tests := []struct {
		name string
		cwd  string
		want string
	}{
		{name: "plain repo", cwd: "/home/sondre/git/supermemory-mcp", want: "repo_supermemory-mcp"},
		{name: "trailing slash", cwd: "/home/sondre/git/supermemory-mcp/", want: "repo_supermemory-mcp"},
		{name: "no separators at all", cwd: "supermemory-mcp", want: "repo_supermemory-mcp"},
		{name: "dots become dashes", cwd: "/w/next.js-app", want: "repo_next-js-app"},
		{name: "spaces become dashes", cwd: "/w/my project", want: "repo_my-project"},
		{name: "underscores survive", cwd: "/w/my_project", want: "repo_my_project"},
		{name: "case is preserved", cwd: "/w/MyProject", want: "repo_MyProject"},
		{name: "leading dot is dropped, not dashed", cwd: "/home/sondre/.dotfiles", want: "repo_dotfiles"},
		{name: "a run of junk collapses to one dash", cwd: "/w/a...  b", want: "repo_a-b"},
		{name: "unicode is transliterated to dashes", cwd: "/w/prosjekt-æøå", want: "repo_prosjekt"},
		{name: "windows path from a windows client", cwd: `C:\Users\sondre\repo`, want: "repo_repo"},
		{name: "windows path with trailing separator", cwd: `C:\Users\sondre\repo\`, want: "repo_repo"},
		// Degenerate inputs fall back to the caller's default bucket rather than
		// erroring: the caller is a hook with nowhere to report a failure.
		{name: "root", cwd: "/", want: ""},
		{name: "empty", cwd: "", want: ""},
		{name: "current directory", cwd: ".", want: ""},
		{name: "parent directory", cwd: "/w/..", want: ""},
		{name: "name sanitizes away entirely", cwd: "/w/日本語", want: ""},
		// A bare drive root is not a repository; the ':' separator rule is what
		// keeps it from becoming the bucket "repo_C".
		{name: "windows drive root", cwd: `C:\`, want: ""},
		{name: "colon is a separator, never a name character", cwd: "/w/user:alice", want: "repo_alice"},
	}
	s := mustScope(t, "sondre")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := s.RepoProject(tt.cwd); got != tt.want {
				t.Fatalf("RepoProject(%q) = %q, want %q", tt.cwd, got, tt.want)
			}
		})
	}
}

// TestRepoProject_TruncatesToTheIdentityBudget: the space left for a project
// name shrinks as the identity grows (see userIDRe), so an over-long directory
// name has to be cut to fit rather than rejected — and the cut must leave a name
// Resolve still accepts.
func TestRepoProject_TruncatesToTheIdentityBudget(t *testing.T) {
	tests := []struct {
		name     string
		userID   string
		wantName int // characters of directory name that survive
	}{
		{name: "short static token", userID: "sondre", wantName: 55},
		{name: "entra oid GUID", userID: "2f0e8a4c-9d31-4b7a-8f6e-1c2d3e4f5a6b", wantName: 53},
		{name: "entra sub", userID: strings.Repeat("s", 43), wantName: 46},
		{name: "at the identity cap", userID: strings.Repeat("u", 64), wantName: 25},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := mustScope(t, tt.userID)
			got := s.RepoProject("/w/" + strings.Repeat("a", 200))
			want := "repo_" + strings.Repeat("a", tt.wantName)
			if got != want {
				t.Fatalf("RepoProject truncated to %q (%d chars), want %q (%d)", got, len(got), want, len(want))
			}
			// The point of the budget: the derived name must resolve.
			tag, shared, err := s.Resolve(got, Write)
			if err != nil {
				t.Fatalf("derived project %q must resolve: %v", got, err)
			}
			if shared {
				t.Fatalf("derived project %q hit a shared alias: %q", got, tag)
			}
			if len(tag) > MaxFinalTagLen {
				t.Fatalf("final tag %q is %d chars, over the %d limit", tag, len(tag), MaxFinalTagLen)
			}
		})
	}
}

// TestRepoProject_TruncationDoesNotLeaveATrailingDash: truncating mid-run of
// sanitized junk would otherwise end the name on '-'. That still matches
// suppliedTagRe, so nothing breaks — it is just an ugly bucket name that two
// nearly-identical directories would spell differently.
func TestRepoProject_TruncationDoesNotLeaveATrailingDash(t *testing.T) {
	s := mustScope(t, "sondre")
	// 54 valid characters then a dot: the 55-character budget cuts exactly where
	// the sanitized '-' lands.
	got := s.RepoProject("/w/" + strings.Repeat("a", 54) + ".tail")
	if strings.HasSuffix(got, "-") {
		t.Fatalf("RepoProject(%q) left a trailing dash: %q", "…a×54.tail", got)
	}
	if got != "repo_"+strings.Repeat("a", 54) {
		t.Fatalf("unexpected truncation: %q", got)
	}
}

// TestRepoProject_PassthroughDerivesTheSameName: the bucket a repository maps to
// must not depend on which scoping mode the gateway runs in, or moving a
// deployment between modes silently orphans everything captured before the move.
func TestRepoProject_PassthroughDerivesTheSameName(t *testing.T) {
	enforced := mustScope(t, "sondre").RepoProject("/w/next.js-app")
	passthrough := NewPassthrough("").RepoProject("/w/next.js-app")
	if enforced != passthrough {
		t.Fatalf("enforced derived %q, passthrough derived %q", enforced, passthrough)
	}
}

// FuzzRepoProject pins the contract the automated callers depend on: for ANY
// working directory, RepoProject returns either "" (use the default bucket) or a
// project name that Resolve accepts, in the caller's own namespace, within
// upstream's length limit. A single input that escapes this turns into a tool
// error on every turn in that directory.
func FuzzRepoProject(f *testing.F) {
	for _, seed := range []string{
		"", "/", ".", "..", "/w/repo", "/w/next.js-app", `C:\w\repo`, "/w/日本語",
		"/w/" + strings.Repeat("a", 200), "/w/---", "/w/...", "/w/a b c",
		"/w/user:alice", "/w/\x00", "/w/-", "/w/_", "//", `\\`, "/w/repo/",
	} {
		f.Add(seed)
	}
	scopes := []Scope{NewPassthrough("")}
	for _, uid := range []string{"sondre", "MixedCaseSubject", strings.Repeat("u", 64)} {
		s, err := New(uid, testShared())
		if err != nil {
			f.Fatal(err)
		}
		scopes = append(scopes, s)
	}

	f.Fuzz(func(t *testing.T, cwd string) {
		for _, s := range scopes {
			project := s.RepoProject(cwd)
			if project == "" {
				continue
			}
			if !suppliedTagRe.MatchString(project) {
				t.Fatalf("user %q: RepoProject(%q) = %q, outside the supplied-tag charset", s.UserID, cwd, project)
			}
			for _, p := range []Permission{Read, Write} {
				tag, shared, err := s.Resolve(project, p)
				if err != nil {
					t.Fatalf("user %q: RepoProject(%q) = %q, which Resolve rejects: %v", s.UserID, cwd, project, err)
				}
				if len(tag) > MaxFinalTagLen {
					t.Fatalf("user %q: RepoProject(%q) produced over-long tag %q", s.UserID, cwd, tag)
				}
				if s.Passthrough() {
					continue
				}
				if shared {
					t.Fatalf("user %q: RepoProject(%q) = %q hit a shared alias", s.UserID, cwd, project)
				}
				if !strings.HasPrefix(tag, userPrefix+s.UserID+":") {
					t.Fatalf("user %q: RepoProject(%q) escaped the namespace: %q", s.UserID, cwd, tag)
				}
			}
		}
	})
}
