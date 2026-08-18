package scoped

import (
	"context"
	"errors"
	"fmt"
	"supermemory-mcp/internal/scope"
	"supermemory-mcp/internal/smclient"
)

// AddDocument queues a document for ingestion under the resolved tag. The
// deprecated plural containerTags field is never set.
func (c *Client) AddDocument(ctx context.Context, project string, doc NewDocument) (*AddDocumentResult, error) {
	if doc.Content == "" {
		return nil, errors.New("document content is required (plaintext or a URL)")
	}
	cl, err := c.begin("add_document", project, scope.Write)
	if err != nil {
		return nil, err
	}
	body := smclient.PostV3DocumentsJSONRequestBody{
		Content:      doc.Content,
		ContainerTag: &cl.tag,
	}
	if doc.CustomID != "" {
		body.CustomId = &doc.CustomID
	}
	if len(doc.Metadata) > 0 {
		md := make(map[string]smclient.PostV3DocumentsJSONBody_Metadata_AdditionalProperties, len(doc.Metadata))
		for k, v := range doc.Metadata {
			// The generated type is a union whose only writer is a From* method;
			// arm 0 is the string arm. It marshals the value into a RawMessage, so
			// the error is a json.Marshal error on a string — unreachable, but
			// swallowing it would hide a regeneration that reorders the arms.
			var val smclient.PostV3DocumentsJSONBody_Metadata_AdditionalProperties
			if err := val.FromPostV3DocumentsJSONBodyMetadata0(v); err != nil {
				return nil, fmt.Errorf("encode metadata %q: %w", k, err)
			}
			md[k] = val
		}
		body.Metadata = &md
	}
	resp, err := c.inner.PostV3DocumentsWithResponse(ctx, body)
	if err != nil {
		c.audit(cl, 0)
		return nil, fmt.Errorf("add document: %w", err)
	}
	c.audit(cl, resp.StatusCode())
	if resp.JSON200 == nil {
		return nil, upstreamErr(cl.op, resp.StatusCode(), resp.Body, header(resp.HTTPResponse))
	}
	return &AddDocumentResult{ID: resp.JSON200.Id, Status: resp.JSON200.Status}, nil
}

// ListDocuments pages through documents visible to the caller. The request
// carries the resolved tag in the (deprecated, possibly upstream-ignored)
// containerTags filter purely to reduce over-fetch; in enforced mode THE
// RESPONSE FILTER IS THE TRUST BOUNDARY — every item's tags are intersected
// with the caller's allowed set, items without tags are dropped (fail closed),
// and upstream totals are never forwarded (design doc §6). Pages can therefore
// be ragged. In passthrough mode there is no boundary to enforce: the page is
// forwarded as upstream returned it, untagged documents included.
func (c *Client) ListDocuments(ctx context.Context, project string, page, limit *int) (*DocumentList, error) {
	cl, err := c.begin("list_documents", project, scope.Read)
	if err != nil {
		return nil, err
	}
	body := smclient.PostV3DocumentsListJSONRequestBody{
		ContainerTags: &[]string{cl.tag},
	}
	if limit != nil {
		body.Limit = &smclient.PostV3DocumentsListJSONBody_Limit{}
		if err := body.Limit.FromPostV3DocumentsListJSONBodyLimit1(float32(*limit)); err != nil {
			return nil, fmt.Errorf("encode limit: %w", err)
		}
	}
	if page != nil {
		body.Page = &smclient.PostV3DocumentsListJSONBody_Page{}
		if err := body.Page.FromPostV3DocumentsListJSONBodyPage1(float32(*page)); err != nil {
			return nil, fmt.Errorf("encode page: %w", err)
		}
	}
	resp, err := c.inner.PostV3DocumentsListWithResponse(ctx, body)
	if err != nil {
		c.audit(cl, 0)
		return nil, fmt.Errorf("list documents: %w", err)
	}
	c.audit(cl, resp.StatusCode())
	if resp.JSON200 == nil {
		return nil, upstreamErr(cl.op, resp.StatusCode(), resp.Body, header(resp.HTTPResponse))
	}
	out := &DocumentList{
		Documents: []Document{},
		Page:      int(resp.JSON200.Pagination.CurrentPage),
		HasMore:   resp.JSON200.Pagination.CurrentPage < resp.JSON200.Pagination.TotalPages,
	}
	passthrough := c.scope.Passthrough()
	if passthrough {
		// Safe to forward here and only here: nothing was filtered out, so the
		// total counts exactly the documents this caller can already list.
		total := int(resp.JSON200.Pagination.TotalItems)
		out.Total = &total
	}
	for _, d := range resp.JSON200.Memories {
		tags := deref(d.ContainerTags)
		if !passthrough {
			if tags = c.visibleTags(tags); len(tags) == 0 {
				continue
			}
		}
		out.Documents = append(out.Documents, Document{
			ID:        d.Id,
			CustomID:  deref(d.CustomId),
			Title:     deref(d.Title),
			Summary:   deref(d.Summary),
			Type:      string(d.Type),
			Status:    string(d.Status),
			Tags:      tags,
			URL:       deref(d.Url),
			CreatedAt: d.CreatedAt,
			UpdatedAt: d.UpdatedAt,
		})
	}
	out.Count = len(out.Documents)
	return out, nil
}

// GetDocument fetches a document by ID and returns it only if at least one of
// its container tags is readable by the caller — the classic IDOR hole in
// designs like this (design doc §5). Documents↔tags are many-to-many
// upstream, so the check is a set intersection, failing closed on documents
// with no tags at all. Denials return ErrNotOwner, surfaced as "not found" to
// avoid an existence oracle; the audit log keeps the truth.
func (c *Client) GetDocument(ctx context.Context, id string) (*Document, error) {
	if id == "" {
		return nil, errors.New("document id is required (find it via supermemory_list_documents)")
	}
	cl := call{op: "get_document", docID: id}
	doc, tags, err := c.fetchDocument(ctx, cl, id)
	if err != nil {
		return nil, err
	}
	if c.scope.Passthrough() {
		// fetchDocument deliberately returns the document tag-less, so the
		// ownership check cannot be skipped by accident. Skipping it here
		// means putting the tags back — dropping this line ships every
		// passthrough document with an empty tag list.
		doc.Tags = tags
		return doc, nil
	}
	visible := c.visibleTags(tags)
	if len(visible) == 0 {
		return nil, fmt.Errorf("document %q: %w", id, ErrNotOwner)
	}
	doc.Tags = visible
	return doc, nil
}

// DeleteDocument deletes a document by ID. In enforced mode it first runs a
// fetch-then-check ownership gate: the delete is sent only when one of the
// document's tags is WRITABLE by the caller (a shared tag can be readable but
// not writable). Never expose a raw by-ID delete in that mode (design doc §5).
// Emits one audit event per upstream call — two for a completed enforced
// delete, one in passthrough, where there is no ownership to establish and the
// pre-fetch would be a wasted round trip.
func (c *Client) DeleteDocument(ctx context.Context, id string) (*DeleteDocumentResult, error) {
	if id == "" {
		return nil, errors.New("document id is required (find it via supermemory_list_documents)")
	}
	cl := call{op: "delete_document", docID: id}
	if c.scope.Passthrough() {
		return c.deleteByID(ctx, cl, id)
	}
	_, tags, err := c.fetchDocument(ctx, cl, id)
	if err != nil {
		return nil, err
	}
	if !c.canWriteAny(tags) {
		if len(c.visibleTags(tags)) > 0 {
			// Readable but not writable: naming the real reason is safe, the
			// caller can already see the document.
			return nil, fmt.Errorf("document %q: %w", id, scope.ErrSharedWriteDenied)
		}
		return nil, fmt.Errorf("document %q: %w", id, ErrNotOwner)
	}
	return c.deleteByID(ctx, cl, id)
}

// deleteByID sends the unconditional by-ID DELETE. It is reached only after
// the ownership gate above, or directly in passthrough mode where there is no
// gate to run.
func (c *Client) deleteByID(ctx context.Context, cl call, id string) (*DeleteDocumentResult, error) {
	resp, err := c.inner.DeleteV3DocumentsByIdWithResponse(ctx, id)
	if err != nil {
		c.audit(cl, 0)
		return nil, fmt.Errorf("delete document: %w", err)
	}
	c.audit(cl, resp.StatusCode())
	if resp.StatusCode() < 200 || resp.StatusCode() >= 300 {
		return nil, upstreamErr(cl.op, resp.StatusCode(), resp.Body, header(resp.HTTPResponse))
	}
	return &DeleteDocumentResult{ID: id, Deleted: true}, nil
}

// fetchDocument performs the by-ID GET shared by GetDocument and
// DeleteDocument, returning the mapped document WITHOUT tags plus the raw
// upstream container tags for the caller's ownership check.
func (c *Client) fetchDocument(ctx context.Context, cl call, id string) (*Document, []string, error) {
	resp, err := c.inner.GetV3DocumentsByIdWithResponse(ctx, id)
	if err != nil {
		c.audit(cl, 0)
		return nil, nil, fmt.Errorf("get document: %w", err)
	}
	c.audit(cl, resp.StatusCode())
	if resp.JSON200 == nil {
		return nil, nil, upstreamErr(cl.op, resp.StatusCode(), resp.Body, header(resp.HTTPResponse))
	}
	d := resp.JSON200
	doc := &Document{
		ID:        d.Id,
		CustomID:  deref(d.CustomId),
		Title:     deref(d.Title),
		Summary:   deref(d.Summary),
		Content:   deref(d.Content),
		Type:      string(d.Type),
		Status:    string(d.Status),
		URL:       deref(d.Url),
		CreatedAt: d.CreatedAt,
		UpdatedAt: d.UpdatedAt,
	}
	if d.Memories != nil {
		for _, m := range *d.Memories {
			doc.Memories = append(doc.Memories, MemoryEntry{
				ID:          m.Id,
				Memory:      m.Memory,
				IsLatest:    m.IsLatest,
				IsForgotten: m.IsForgotten,
				IsStatic:    m.IsStatic,
				Version:     m.Version,
				CreatedAt:   m.CreatedAt,
				UpdatedAt:   deref(m.UpdatedAt),
			})
		}
	}
	return doc, deref(d.ContainerTags), nil
}
