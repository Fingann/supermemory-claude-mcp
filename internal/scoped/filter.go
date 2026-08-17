package scoped

import "supermemory-mcp/internal/scope"

// visibleTags intersects a resource's upstream container tags with the
// caller's readable set (design doc §6) and rewrites the survivors to display
// form (own prefix stripped, shared tags as their alias). An empty result
// means the resource is not visible — callers must fail closed on it. Tags
// the caller may NOT see are dropped, never displayed: a document shared into
// both a shared tag and another user's namespace must not leak that other
// namespace's name.
func (c *Client) visibleTags(containerTags []string) []string {
	var out []string
	for _, t := range containerTags {
		if c.scope.Allowed(t) {
			out = append(out, c.scope.Display(t))
		}
	}
	return out
}

// canWriteAny reports whether the caller may write at least one of the
// resource's container tags — the gate for by-ID mutations.
func (c *Client) canWriteAny(containerTags []string) bool {
	for _, t := range containerTags {
		if c.scope.AllowedFor(t, scope.Write) {
			return true
		}
	}
	return false
}
