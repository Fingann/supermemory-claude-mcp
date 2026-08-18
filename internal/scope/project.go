package scope

import "strings"

// maxSuppliedTagLen is suppliedTagRe's upper bound, spelled as a number so the
// derivation below can do arithmetic with it. TestSuppliedTagLenMatchesRegex
// guards the two against drifting apart.
const maxSuppliedTagLen = 60

// RepoProject derives the project name for a working directory: the
// `repo_<repository-name>` bucket, computed from the last element of cwd so a
// caller that knows a path and nothing else converges on the name the LLM would
// have picked from the repository name.
//
// The result is guaranteed to be resolvable by this Scope. That guarantee is
// the reason this function returns a string rather than (string, error): its
// callers are automated — a client hook firing at the end of every turn has
// nobody to report an error to and no way to retry with a better name — so
// every input has to map to something usable:
//
//   - Characters outside the supplied-tag charset collapse to '-'. This is not
//     a corner case: a directory called `next.js-app` is entirely ordinary, and
//     under the un-sanitized name every single turn in it would fail.
//   - The name is truncated to what the caller's identity leaves inside
//     MaxFinalTagLen. A 43-character OIDC `sub` leaves 46 characters for the
//     name; a 64-character one leaves 25.
//   - A degenerate directory ("/", "", "..", or a name that sanitizes away to
//     nothing) returns "", which Resolve maps to the caller's default bucket.
//     Filing a turn under the personal default is a slightly wrong bucket;
//     erroring would discard the turn altogether.
//
// Case is preserved deliberately. Upstream container tags are case-sensitive,
// and an LLM passing repo_<repository-name> uses the repository's own casing,
// so folding case here would split one repository across two buckets instead of
// merging two spellings into one.
func (s Scope) RepoProject(cwd string) string {
	name := sanitizeProjectName(lastPathElement(cwd))
	if name == "" {
		return ""
	}
	room := s.projectBudget() - len(repoPrefix)
	if room < 1 {
		// Unreachable at the current bounds — even a 64-character identity
		// leaves 25 characters — but if either bound ever moves, falling back to
		// the default bucket keeps the "always resolvable" contract instead of
		// returning a name Resolve would reject.
		return ""
	}
	if len(name) > room {
		// Byte-slicing is safe: sanitizeProjectName only ever emits ASCII.
		if name = strings.TrimRight(name[:room], "-"); name == "" {
			return ""
		}
	}
	return repoPrefix + name
}

// projectBudget is how many characters of supplied project name still fit
// inside upstream's containerTag limit once this scope's identity prefix is
// accounted for. Passthrough scopes could afford more (no prefix, and
// passthroughTagRe allows the full 100), but they are held to the same bound on
// purpose: a repository should derive the same bucket name whichever scoping
// mode the gateway happens to run in.
func (s Scope) projectBudget() int {
	budget := maxSuppliedTagLen
	if !s.passthrough {
		if room := MaxFinalTagLen - len(userPrefix+s.UserID+":"); room < budget {
			budget = room
		}
	}
	return budget
}

// sanitizeProjectName maps arbitrary text into the supplied-tag charset:
// permitted characters pass through, every run of anything else becomes a
// single '-', and leading/trailing separators are dropped. The output is
// therefore either empty or a valid suppliedTagRe match.
func sanitizeProjectName(raw string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
			prevDash = r == '-'
		default:
			// Nothing is emitted until a real character has been seen, so a
			// hidden directory (".config") loses the dot rather than gaining a
			// leading '-'.
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	return strings.TrimRight(b.String(), "-")
}

// lastPathElement returns the final element of a client-supplied working
// directory. It deliberately avoids path/filepath: the path was produced on the
// CLIENT's machine, and this gateway routinely runs on a different OS (a Linux
// container serving a Windows editor), so both separators are honoured
// regardless of where the binary itself was compiled.
//
// ':' counts as a separator too. That makes a bare Windows drive root ("C:\")
// degenerate rather than the bucket "repo_C", and it means the one character
// this package bans everywhere — the `user:<id>:<tag>` delimiter — cannot reach
// the sanitizer at all. Sanitizing would neutralize it anyway; keeping it out
// entirely means the anti-prefix-smuggling rule does not rest on that.
func lastPathElement(cwd string) string {
	cwd = strings.TrimRight(cwd, `/\`)
	if i := strings.LastIndexAny(cwd, `/\:`); i >= 0 {
		return cwd[i+1:]
	}
	return cwd
}
