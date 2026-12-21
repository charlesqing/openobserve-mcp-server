package tools

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/charlesqing/openobserve-mcp-server/internal/audit"
	"github.com/charlesqing/openobserve-mcp-server/internal/client"
	"github.com/charlesqing/openobserve-mcp-server/internal/output"
)

// normalizeTimestamp converts s/ms/us/ns Unix timestamps to microseconds.
//
// Unit detection uses digit-count bands that are explicit and documented:
// <=10 digits = seconds, 11-13 = milliseconds, 14-16 = microseconds
// (OpenObserve's native unit), 17-19 = nanoseconds. This makes the 11/12-digit
// case unambiguous (milliseconds -> year 2001-2033) instead of silently
// mixing units. A plausibility ceiling (year 2286 in microseconds) plus
// overflow-safe multiplication reject nonsensical out-of-range values.
func normalizeTimestamp(value int64, fieldName string) (int64, error) {
	if value <= 0 {
		return 0, client.NewUserError(fmt.Sprintf("%s must be a positive Unix timestamp.", fieldName))
	}
	digits := len(strconv.FormatInt(value, 10))
	var micros int64
	switch {
	case digits <= 10: // seconds
		micros = safeMul(value, 1_000_000)
	case digits <= 13: // milliseconds
		micros = safeMul(value, 1_000)
	case digits <= 16: // microseconds (OpenObserve native unit)
		micros = value
	case digits <= 19: // nanoseconds
		micros = value / 1_000
	default:
		return 0, client.NewUserError(fmt.Sprintf("%s must be a Unix timestamp in seconds, milliseconds, microseconds, or nanoseconds.", fieldName))
	}
	// Plausibility check: reject values that normalize outside a sane epoch.
	// Use math.MaxInt64 as the sentinel for overflow from safeMul.
	if micros == math.MaxInt64 || micros < 0 || micros > 10_000_000_000_000_000 {
		return 0, client.NewUserError(fmt.Sprintf("%s is outside the supported Unix timestamp range.", fieldName))
	}
	return micros, nil
}

// safeMul multiplies and returns math.MaxInt64 on overflow.
func safeMul(a, b int64) int64 {
	if a > 0 && b > 0 && a > math.MaxInt64/b {
		return math.MaxInt64
	}
	return a * b
}

func normalizeTimeRange(start, end int64) (int64, int64, error) {
	s, err := normalizeTimestamp(start, "start_time")
	if err != nil {
		return 0, 0, err
	}
	e, err := normalizeTimestamp(end, "end_time")
	if err != nil {
		return 0, 0, err
	}
	if s > e {
		return 0, 0, client.NewUserError("start_time must be less than or equal to end_time after normalization to microseconds.")
	}
	return s, e, nil
}

func defaults(v string, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func defaultInt(v int, fallback int) int {
	if v <= 0 {
		return fallback
	}
	return v
}

// resolveOrg returns the explicit org or the client's resolved default and
// records the effective organization in the audit trail.
func resolveOrg(ctx context.Context, c *client.Client, orgID string) (string, error) {
	org := strings.TrimSpace(orgID)
	if org == "" {
		resolved, err := c.ResolveOrgID(ctx)
		if err != nil {
			return "", err
		}
		org = resolved
	}
	audit.AddResolvedOrg(ctx, org)
	return org, nil
}

func parseOrgIDs(value string) []string {
	out := []string{}
	for _, part := range strings.Split(value, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// maxAggregateOrgs caps how many organizations a single aggregate tool call
// may fan out to. Without it, all_orgs=true on an instance with hundreds of
// orgs would queue hundreds of backend requests per tool call.
const maxAggregateOrgs = 50

func resolveTargetOrgs(ctx context.Context, c *client.Client, orgIDs string, allOrgs bool) ([]string, error) {
	if allOrgs {
		ids, err := c.ListOrganizations(ctx)
		if err != nil {
			return nil, err
		}
		if len(ids) > maxAggregateOrgs {
			return nil, client.NewUserError(fmt.Sprintf("%d organizations found; aggregate calls are capped at %d per request. Use org_ids to target a subset.", len(ids), maxAggregateOrgs))
		}
		audit.SetResolvedOrgs(ctx, ids)
		return ids, nil
	}
	ids := parseOrgIDs(orgIDs)
	if len(ids) == 0 {
		org, err := c.ResolveOrgID(ctx)
		if err != nil {
			return nil, err
		}
		ids = []string{org}
	}
	if len(ids) > maxAggregateOrgs {
		return nil, client.NewUserError(fmt.Sprintf("%d org_ids requested; aggregate calls are capped at %d per request.", len(ids), maxAggregateOrgs))
	}
	audit.SetResolvedOrgs(ctx, ids)
	return ids, nil
}

const maxAggregateWorkers = 8

// gatherPerOrg fetches each org concurrently, preserving input order and per-org errors.
func gatherPerOrg(ids []string, fetch func(string) (any, error)) ([]output.OrgResult, output.ErrorMap) {
	results := make([]*output.OrgResult, len(ids))
	errs := output.ErrorMap{}
	if len(ids) == 0 {
		return []output.OrgResult{}, errs
	}
	sem := make(chan struct{}, maxAggregateWorkers)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i, org := range ids {
		wg.Add(1)
		go func(index int, target string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			raw, err := fetch(target)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[target] = client.PublicErrorText(err)
				return
			}
			results[index] = &output.OrgResult{OrgID: target, Raw: raw}
		}(i, org)
	}
	wg.Wait()
	out := []output.OrgResult{}
	for _, r := range results {
		if r != nil {
			out = append(out, *r)
		}
	}
	return out, errs
}
