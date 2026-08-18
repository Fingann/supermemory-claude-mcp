package scoped

import (
	"context"
	"fmt"
	"supermemory-mcp/internal/scope"
)

// ListProjects enumerates the memory buckets visible to the caller — the
// discovery half of the project taxonomy (personal default, per-repo buckets,
// operator-configured shared buckets). The upstream endpoint takes no filter
// parameters, so full-fetch-then-filter is the only option (design doc §6,
// §10): in enforced mode every row is gated by scope.Allowed, names are
// rewritten to display form, and Count is recomputed post-filter — the
// filtered-out volume never leaks. There is no supplied tag to resolve, so the
// audit event carries empty tag fields, the same shape as get_document.
func (c *Client) ListProjects(ctx context.Context) (*ProjectList, error) {
	cl := call{op: "list_projects"}
	resp, err := c.inner.GetV3ContainerTagsListWithResponse(ctx)
	if err != nil {
		c.audit(cl, 0)
		return nil, fmt.Errorf("list projects: %w", err)
	}
	c.audit(cl, resp.StatusCode())
	if resp.JSON200 == nil {
		return nil, upstreamErr(cl.op, resp.StatusCode(), resp.Body, header(resp.HTTPResponse))
	}

	out := &ProjectList{Projects: []Project{}}
	if c.scope.Passthrough() {
		// No boundary to enforce: every row verbatim, no kind/access labels —
		// they only mean something when tags carry an identity.
		for _, t := range *resp.JSON200 {
			out.Projects = append(out.Projects, Project{
				Name:          t.ContainerTag,
				Description:   deref(t.Description),
				MemoryCount:   int(t.MemoryCount),
				DocumentCount: int(t.DocumentCount),
				LastActivity:  deref(t.LastActivityAt),
			})
		}
		appendDefaultIfMissing(out, "")
		out.Count = len(out.Projects)
		return out, nil
	}

	shared := c.scope.ReadableShared()
	sharedByTag := make(map[string]scope.SharedView, len(shared))
	for _, sv := range shared {
		sharedByTag[sv.Tag] = sv
	}
	seen := make(map[string]bool)
	for _, t := range *resp.JSON200 {
		if !c.scope.Allowed(t.ContainerTag) {
			continue
		}
		seen[t.ContainerTag] = true
		p := Project{
			Name:          c.scope.Display(t.ContainerTag),
			Description:   deref(t.Description),
			MemoryCount:   int(t.MemoryCount),
			DocumentCount: int(t.DocumentCount),
			LastActivity:  deref(t.LastActivityAt),
		}
		if c.scope.Owns(t.ContainerTag) {
			p.Kind = KindPersonal
		} else {
			// Allowed but not owned means a readable shared tag, so the
			// allowlist lookup always hits.
			p.Kind = KindShared
			sv := sharedByTag[t.ContainerTag]
			p.Access, p.Purpose = accessLabel(sv.Writable), sv.Description
		}
		out.Projects = append(out.Projects, p)
	}
	// Configured shared buckets nobody has written to yet must still be
	// discoverable — an LLM told "only store team knowledge in a listed shared
	// bucket" needs to see them before the first write.
	for _, sv := range shared {
		if seen[sv.Tag] {
			continue
		}
		out.Projects = append(out.Projects, Project{
			Name:    sv.Alias,
			Kind:    KindShared,
			Access:  accessLabel(sv.Writable),
			Purpose: sv.Description,
		})
	}
	appendDefaultIfMissing(out, KindPersonal)
	out.Count = len(out.Projects)
	return out, nil
}

// appendDefaultIfMissing makes the taxonomy's personal bucket (#1: omit
// `project`) discoverable even before anything was stored in it: a listing
// that omits "default" would point the "reuse an existing bucket" guidance at
// an incomplete list. kind is what the caller's mode stamps on its rows
// (KindPersonal in enforced mode, "" in passthrough). A shared alias that
// happens to be named "default" does not count as the personal bucket.
func appendDefaultIfMissing(out *ProjectList, kind string) {
	for _, p := range out.Projects {
		if p.Name == "default" && p.Kind != KindShared {
			return
		}
	}
	out.Projects = append(out.Projects, Project{Name: "default", Kind: kind})
}

// accessLabel renders a SharedView's write bit as the Project.Access value.
func accessLabel(writable bool) string {
	if writable {
		return AccessReadWrite
	}
	return AccessRead
}
