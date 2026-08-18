package scope

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// upstreamTagRe is supermemory's own containerTag charset/length rule; shared
// upstream tags may use `:` for hierarchy (e.g. platform:shared).
var upstreamTagRe = regexp.MustCompile(`^[a-zA-Z0-9_:-]{1,100}$`)

// maxDescriptionLen caps a shared tag's purpose line: it is prose an LLM reads
// in a tool result, not a place for whole documents.
const maxDescriptionLen = 500

// repoPrefix is the steering-text convention for repository buckets
// (repo_<reponame>). Reserving it for aliases keeps an operator from creating
// a shared bucket that shadows every user's private repo bucket — which also
// makes RepoProject's derived names safe to hand straight to Resolve: they can
// never take the shared-alias branch, so a derived project always resolves into
// the caller's own namespace.
const repoPrefix = "repo_"

// SharedTag is one entry of the deploy-time shared-tag allowlist (design doc
// §7): clients address it by Alias, upstream stores it under Tag, and the
// access lists say who may read and write it. Cross-user memory is deliberate,
// never emergent — this list is config, not API-mutable.
type SharedTag struct {
	// Alias is what clients supply and see; same charset as personal tags.
	Alias string
	// Tag is the actual upstream containerTag, used verbatim.
	Tag string
	// Read lists who may search/list/get under this tag.
	Read AccessList
	// Write lists who may add/update/delete under this tag. Keep this narrower
	// than Read: a team-wide readable store with few writers keeps quality high.
	Write AccessList
	// Description is the operator-authored purpose line surfaced to LLMs when
	// they discover this bucket (e.g. "team-wide infrastructure knowledge").
	// Free text — it never enters a tag — but capped by ValidateShared.
	Description string
}

// SharedView is the caller-facing view of one readable shared tag: a narrowed
// value type so the internal access lists (their backing arrays in
// particular) are never handed out of the scope package.
type SharedView struct {
	// Alias is the client-facing name (what Display renders).
	Alias string
	// Tag is the final upstream containerTag.
	Tag string
	// Description is the operator-authored purpose line.
	Description string
	// Writable reports whether the viewing user may also write this tag.
	Writable bool
}

// AccessList names who may perform an action on a shared tag: everyone (All)
// or an explicit set of user IDs. The zero value allows no one.
type AccessList struct {
	All   bool
	Users []string
}

// Allows reports whether the given user is in the access list.
func (a AccessList) Allows(userID string) bool {
	return a.All || slices.Contains(a.Users, userID)
}

// ValidateShared checks a shared-tag allowlist at config load time. Errors
// name the failing entry so a deploy-time typo is a ten-second fix. The
// critical rule: an upstream shared tag must never start with `user:`, or it
// could collide with (and expose) a personal namespace.
func ValidateShared(tags []SharedTag) error {
	seen := make(map[string]bool, len(tags))
	for i, st := range tags {
		if !suppliedTagRe.MatchString(st.Alias) {
			return fmt.Errorf("shared tag %d: alias %q must match %s", i, st.Alias, suppliedTagRe)
		}
		if strings.HasPrefix(st.Alias, repoPrefix) {
			return fmt.Errorf("shared tag %d: alias %q must not start with %q (reserved for repository buckets)",
				i, st.Alias, repoPrefix)
		}
		if seen[st.Alias] {
			return fmt.Errorf("shared tag %d: duplicate alias %q", i, st.Alias)
		}
		seen[st.Alias] = true
		if !upstreamTagRe.MatchString(st.Tag) {
			return fmt.Errorf("shared tag %d (%s): tag %q must match %s", i, st.Alias, st.Tag, upstreamTagRe)
		}
		if strings.HasPrefix(st.Tag, userPrefix) {
			return fmt.Errorf("shared tag %d (%s): tag %q must not start with %q (reserved for personal namespaces)",
				i, st.Alias, st.Tag, userPrefix)
		}
		for _, u := range append(st.Read.Users, st.Write.Users...) {
			if !userIDRe.MatchString(u) {
				return fmt.Errorf("shared tag %d (%s): user id %q must match %s", i, st.Alias, u, userIDRe)
			}
		}
		if len(st.Description) > maxDescriptionLen {
			return fmt.Errorf("shared tag %d (%s): description is %d chars, max %d",
				i, st.Alias, len(st.Description), maxDescriptionLen)
		}
	}
	return nil
}
