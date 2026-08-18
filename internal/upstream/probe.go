// Package upstream holds the one-shot startup probe against
// supermemory-server. The probe is diagnostic only: the gateway serves either
// way (a crash-looping gateway would couple its lifecycle to the upstream's),
// but the two classic misconfigs — wrong base URL, wrong master key — surface
// in the first log lines instead of at the first tool call.
package upstream

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// Status classifies the probe outcome.
type Status int

const (
	// StatusOK: reachable and the master key was accepted.
	StatusOK Status = iota
	// StatusUnauthorized: reachable but the master key was rejected (401/403);
	// waiting will not fix it.
	StatusUnauthorized
	// StatusUnreachable: the request never got an HTTP response (refused,
	// DNS, timeout); typically transient.
	StatusUnreachable
	// StatusUnexpected: an HTTP response outside the classified set.
	StatusUnexpected
)

// Result carries the classification plus the underlying error, if any.
type Result struct {
	Status Status
	Err    error
}

// probePath is the endpoint the probe calls: the cheapest documented
// authenticated GET that needs no parameters and no body.
//
// It is emphatically NOT /v3/settings, which this probe used to call. The
// vendored spec declares /v3/settings as PATCH-only, so a GET could never
// return 2xx: StatusOK was unreachable and a perfectly healthy deployment
// logged "unexpected response to the startup probe" on every boot — the exact
// misconfiguration signal this package exists to provide, permanently stuck on.
// /v3/container-tags/list takes no parameters and declares a 401, so it
// exercises reachability and the master key together, which is the whole job.
const probePath = "/v3/container-tags/list"

// Probe issues one authenticated request to probePath — the cheapest call that
// exercises both reachability and the key — bounded by timeout.
func Probe(ctx context.Context, baseURL, apiKey string, timeout time.Duration) Result {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+probePath, nil)
	if err != nil {
		return Result{Status: StatusUnreachable, Err: err}
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)

	//nolint:gosec // G704: baseURL is operator-controlled deploy config (SUPERMEMORY_BASE_URL), not caller input.
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return Result{Status: StatusUnreachable, Err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return Result{Status: StatusOK}
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return Result{Status: StatusUnauthorized, Err: fmt.Errorf("upstream returned %s", resp.Status)}
	default:
		return Result{Status: StatusUnexpected, Err: fmt.Errorf("upstream returned %s", resp.Status)}
	}
}
