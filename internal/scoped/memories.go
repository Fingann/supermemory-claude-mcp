package scoped

import (
	"context"
	"errors"
	"fmt"
	"supermemory-mcp/internal/scope"
	"supermemory-mcp/internal/smclient"
)

// Search runs a v4 search under the resolved tag. The plural containerTags
// field is deliberately never set — one request, one namespace (policy, not
// spec: the spec still allows the plural on v4 search).
func (c *Client) Search(ctx context.Context, project, query string, limit *int) (*SearchResult, error) {
	cl, err := c.begin("search", project, scope.Read)
	if err != nil {
		return nil, err
	}
	resp, err := c.inner.PostV4SearchWithResponse(ctx, smclient.PostV4SearchJSONRequestBody{
		Q:            query,
		ContainerTag: &cl.tag,
		Limit:        limit,
	})
	if err != nil {
		c.audit(cl, 0)
		return nil, fmt.Errorf("search: %w", err)
	}
	c.audit(cl, resp.StatusCode())
	if resp.JSON200 == nil {
		return nil, upstreamErr(cl.op, resp.StatusCode(), resp.Body, header(resp.HTTPResponse))
	}
	out := &SearchResult{
		Results: make([]SearchHit, 0, len(resp.JSON200.Results)),
		Total:   int(resp.JSON200.Total),
		Timing:  float64(resp.JSON200.Timing),
	}
	for _, r := range resp.JSON200.Results {
		out.Results = append(out.Results, SearchHit{
			ID:         r.Id,
			Memory:     deref(r.Memory),
			Chunk:      deref(r.Chunk),
			Similarity: float64(r.Similarity),
			Metadata:   deref(r.Metadata),
			UpdatedAt:  r.UpdatedAt,
		})
	}
	return out, nil
}

// AddMemories creates memories under the resolved tag. Creation is
// asynchronous upstream (a backing document is queued); results are
// searchable only after processing completes.
func (c *Client) AddMemories(ctx context.Context, project string, memories []NewMemory) (*AddMemoriesResult, error) {
	if len(memories) == 0 {
		return nil, errors.New("at least one memory is required")
	}
	cl, err := c.begin("add_memories", project, scope.Write)
	if err != nil {
		return nil, err
	}
	body := smclient.PostV4MemoriesJSONRequestBody{ContainerTag: cl.tag}
	// The element type is the generated inline struct, restated verbatim
	// (anonymous types are identical when fields, tags, and order match).
	body.Memories = make([]struct {
		Content         string                                                                             `json:"content"`
		ForgetAfter     *string                                                                            `json:"forgetAfter,omitempty"`
		ForgetReason    *string                                                                            `json:"forgetReason,omitempty"`
		IsStatic        *bool                                                                              `json:"isStatic,omitempty"`
		Metadata        *map[string]smclient.PostV4MemoriesJSONBody_Memories_Metadata_AdditionalProperties `json:"metadata,omitempty"`
		TemporalContext *struct {
			DocumentDate *string   `json:"documentDate,omitempty"`
			EventDate    *[]string `json:"eventDate,omitempty"`
		} `json:"temporalContext,omitempty"`
	}, len(memories))
	for i, m := range memories {
		body.Memories[i].Content = m.Content
		if m.IsStatic {
			isStatic := true
			body.Memories[i].IsStatic = &isStatic
		}
	}
	resp, err := c.inner.PostV4MemoriesWithResponse(ctx, body)
	if err != nil {
		c.audit(cl, 0)
		return nil, fmt.Errorf("add memories: %w", err)
	}
	c.audit(cl, resp.StatusCode())
	if resp.JSON201 == nil {
		return nil, upstreamErr(cl.op, resp.StatusCode(), resp.Body, header(resp.HTTPResponse))
	}
	out := &AddMemoriesResult{
		DocumentID: deref(resp.JSON201.DocumentId),
		Memories:   make([]AddedMemory, 0, len(resp.JSON201.Memories)),
	}
	for _, m := range resp.JSON201.Memories {
		out.Memories = append(out.Memories, AddedMemory{ID: m.Id, Memory: m.Memory, IsStatic: m.IsStatic})
	}
	return out, nil
}

// ListMemories pages through the caller's memories under the resolved tag.
// The request-side containerTags filter is the boundary here: v4 list
// responses carry no tags to re-check, but the field is required upstream and
// scoped to exactly one owned tag.
func (c *Client) ListMemories(ctx context.Context, project string, page, limit *int) (*MemoryList, error) {
	cl, err := c.begin("list_memories", project, scope.Read)
	if err != nil {
		return nil, err
	}
	body := smclient.PostV4MemoriesListJSONRequestBody{ContainerTags: []string{cl.tag}}
	if limit != nil {
		body.Limit = &smclient.PostV4MemoriesListJSONBody_Limit{}
		if err := body.Limit.FromPostV4MemoriesListJSONBodyLimit1(float32(*limit)); err != nil {
			return nil, fmt.Errorf("encode limit: %w", err)
		}
	}
	if page != nil {
		body.Page = &smclient.PostV4MemoriesListJSONBody_Page{}
		if err := body.Page.FromPostV4MemoriesListJSONBodyPage1(float32(*page)); err != nil {
			return nil, fmt.Errorf("encode page: %w", err)
		}
	}
	resp, err := c.inner.PostV4MemoriesListWithResponse(ctx, body)
	if err != nil {
		c.audit(cl, 0)
		return nil, fmt.Errorf("list memories: %w", err)
	}
	c.audit(cl, resp.StatusCode())
	if resp.JSON200 == nil {
		return nil, upstreamErr(cl.op, resp.StatusCode(), resp.Body, header(resp.HTTPResponse))
	}
	out := &MemoryList{
		Memories: make([]MemoryEntry, 0, len(resp.JSON200.MemoryEntries)),
		Pagination: Pagination{
			CurrentPage: int(resp.JSON200.Pagination.CurrentPage),
			TotalItems:  int(resp.JSON200.Pagination.TotalItems),
			TotalPages:  int(resp.JSON200.Pagination.TotalPages),
		},
	}
	for _, m := range resp.JSON200.MemoryEntries {
		out.Memories = append(out.Memories, MemoryEntry{
			ID:          m.Id,
			Memory:      m.Memory,
			IsLatest:    m.IsLatest,
			IsForgotten: m.IsForgotten,
			IsStatic:    m.IsStatic,
			Version:     int(m.Version),
			Metadata:    deref(m.Metadata),
			CreatedAt:   m.CreatedAt,
			UpdatedAt:   m.UpdatedAt,
		})
	}
	return out, nil
}

// UpdateMemory creates a new version of a memory under the resolved tag. The
// memory is addressed by ID only: upstream also supports exact-content match,
// which is a footgun on a mutating operation and deliberately not exposed.
func (c *Client) UpdateMemory(ctx context.Context, project, id, newContent string) (*UpdateMemoryResult, error) {
	if id == "" {
		return nil, errors.New("memory id is required (find it via list or search)")
	}
	cl, err := c.begin("update_memory", project, scope.Write)
	if err != nil {
		return nil, err
	}
	resp, err := c.inner.PatchV4MemoriesWithResponse(ctx, smclient.PatchV4MemoriesJSONRequestBody{
		ContainerTag: cl.tag,
		Id:           &id,
		NewContent:   newContent,
	})
	if err != nil {
		c.audit(cl, 0)
		return nil, fmt.Errorf("update memory: %w", err)
	}
	c.audit(cl, resp.StatusCode())
	if resp.JSON200 == nil {
		return nil, upstreamErr(cl.op, resp.StatusCode(), resp.Body, header(resp.HTTPResponse))
	}
	return &UpdateMemoryResult{
		ID:             resp.JSON200.Id,
		Memory:         resp.JSON200.Memory,
		Version:        int(resp.JSON200.Version),
		ParentMemoryID: deref(resp.JSON200.ParentMemoryId),
		CreatedAt:      resp.JSON200.CreatedAt,
	}, nil
}

// DeleteMemory forgets a memory under the resolved tag, addressed by ID only
// (see UpdateMemory). A foreign ID simply won't match inside the caller's
// namespace — the tag scoping is the ownership check.
func (c *Client) DeleteMemory(ctx context.Context, project, id, reason string) (*DeleteMemoryResult, error) {
	if id == "" {
		return nil, errors.New("memory id is required (find it via list or search)")
	}
	cl, err := c.begin("delete_memory", project, scope.Write)
	if err != nil {
		return nil, err
	}
	body := smclient.DeleteV4MemoriesJSONRequestBody{ContainerTag: cl.tag, Id: &id}
	if reason != "" {
		body.Reason = &reason
	}
	resp, err := c.inner.DeleteV4MemoriesWithResponse(ctx, body)
	if err != nil {
		c.audit(cl, 0)
		return nil, fmt.Errorf("delete memory: %w", err)
	}
	c.audit(cl, resp.StatusCode())
	if resp.JSON200 == nil {
		return nil, upstreamErr(cl.op, resp.StatusCode(), resp.Body, header(resp.HTTPResponse))
	}
	return &DeleteMemoryResult{ID: resp.JSON200.Id, Forgotten: resp.JSON200.Forgotten}, nil
}

// GetProfile returns the static/dynamic memory profile for the resolved tag.
func (c *Client) GetProfile(ctx context.Context, project string) (*Profile, error) {
	cl, err := c.begin("get_profile", project, scope.Read)
	if err != nil {
		return nil, err
	}
	resp, err := c.inner.PostV4ProfileWithResponse(ctx, smclient.PostV4ProfileJSONRequestBody{
		ContainerTag: cl.tag,
	})
	if err != nil {
		c.audit(cl, 0)
		return nil, fmt.Errorf("get profile: %w", err)
	}
	c.audit(cl, resp.StatusCode())
	if resp.JSON200 == nil {
		return nil, upstreamErr(cl.op, resp.StatusCode(), resp.Body, header(resp.HTTPResponse))
	}
	return &Profile{
		Static:  deref(resp.JSON200.Profile.Static),
		Dynamic: deref(resp.JSON200.Profile.Dynamic),
		Buckets: deref(resp.JSON200.Profile.Buckets),
	}, nil
}
