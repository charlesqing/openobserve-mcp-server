// Package client is the Go counterpart of openobserve_client.py.
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"net"

	"github.com/charlesqing/openobserve-mcp-server/internal/config"
	"github.com/charlesqing/openobserve-mcp-server/internal/version"
)

const (
	packageName      = "openobserve-mcp-server"
	maxResponseBytes = 32 << 20 // 32 MiB response cap
)

// APIError mirrors OpenObserveApiError. RawBody is retained server-side only.
type APIError struct {
	StatusCode int
	Message    string
	RawBody    string
}

func (e *APIError) Error() string { return e.Message }

// Client is safe for concurrent use; it reuses a single http.Client with a
// pooled transport and caches the resolved org id.
type Client struct {
	cfg         *config.Config
	http        *http.Client
	orgMu       sync.Mutex
	orgID       string
	orgResolved bool // only set on success; failures are retried on the next call
	hasOrgCfg   bool
}

// New builds a pooled HTTP client. Connections are reused across tool calls.
func New(cfg *config.Config) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 100
	transport.MaxIdleConnsPerHost = 20
	transport.MaxConnsPerHost = 20
	transport.IdleConnTimeout = 90 * time.Second
	if !cfg.VerifySSL {
		if transport.TLSClientConfig == nil {
			transport.TLSClientConfig = &tls.Config{}
		}
		transport.TLSClientConfig.InsecureSkipVerify = true // #nosec G402 - explicit OO_VERIFY_SSL=false
	}
	return &Client{
		cfg:       cfg,
		http:      &http.Client{Transport: transport, Timeout: time.Duration(cfg.TimeoutSeconds * float64(time.Second))},
		hasOrgCfg: cfg.OrgID != "",
	}
}

type queryParam struct {
	Key   string
	Value string
}

// RequestJSON performs a JSON request against the OpenObserve API.
func (c *Client) RequestJSON(ctx context.Context, method, path string, query []queryParam, body any) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	u := c.buildURL(path, query)

	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, &APIError{StatusCode: 0, Message: "failed to encode request body"}
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return nil, &APIError{StatusCode: 0, Message: "failed to build request"}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", packageName+"/"+version.String())
	if auth := c.authHeader(); auth != "" {
		req.Header.Set("Authorization", auth)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			return nil, &APIError{StatusCode: 0, Message: "Failed to reach OpenObserve API: request timed out."}
		}
		return nil, &APIError{StatusCode: 0, Message: "Failed to reach OpenObserve API: transport error"}
	}
	defer resp.Body.Close()

	// Pre-check Content-Length when the server declares it, so oversized
	// responses fail fast with a clear message instead of being silently
	// truncated and reported as "invalid JSON".
	if resp.ContentLength > maxResponseBytes {
		return nil, &APIError{StatusCode: resp.StatusCode, Message: "OpenObserve API response exceeded the 32 MiB size limit"}
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if readErr != nil {
		return nil, &APIError{StatusCode: resp.StatusCode, Message: "failed to read response body"}
	}
	if len(raw) > maxResponseBytes {
		return nil, &APIError{StatusCode: resp.StatusCode, Message: "OpenObserve API response exceeded the 32 MiB size limit"}
	}
	text := string(raw)

	if resp.StatusCode >= 400 {
		return nil, &APIError{
			StatusCode: resp.StatusCode,
			Message:    c.formatHTTPError(resp.StatusCode, text, path),
			RawBody:    text,
		}
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, &APIError{StatusCode: resp.StatusCode, Message: "OpenObserve API returned invalid JSON."}
	}
	return out, nil
}

// Query helper: convert a map to a deterministic sorted param slice.
func Q(pairs map[string]string) []queryParam {
	keys := make([]string, 0, len(pairs))
	for k := range pairs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]queryParam, 0, len(keys))
	for _, k := range keys {
		out = append(out, queryParam{Key: k, Value: pairs[k]})
	}
	return out
}

func (c *Client) buildURL(path string, query []queryParam) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := c.cfg.BaseURL + path
	if len(query) > 0 {
		vals := url.Values{}
		for _, q := range query {
			vals.Set(q.Key, q.Value)
		}
		u += "?" + vals.Encode()
	}
	return u
}

// OrgPath formats an org-scoped path with URL-escaped path params.
// orgID is escaped too (fixes the Python version's unescaped-org injection).
func (c *Client) OrgPath(ctx context.Context, template string, orgID string, params map[string]string) (string, error) {
	if orgID == "" {
		var err error
		orgID, err = c.ResolveOrgID(ctx)
		if err != nil {
			return "", err
		}
	}
	repl := map[string]string{"org_id": url.PathEscape(orgID)}
	for k, v := range params {
		repl[k] = url.PathEscape(v)
	}
	out := template
	for k, v := range repl {
		out = strings.ReplaceAll(out, "{"+k+"}", v)
	}
	return out, nil
}

func (c *Client) authHeader() string {
	if c.cfg.AuthMode == "basic" {
		raw := c.cfg.Username + ":" + c.cfg.Password
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(raw))
	}
	return "Bearer " + c.cfg.Token
}

// ResolveOrgID lazily resolves the org id, mirroring the Python single-org
// inference. Only successes are cached: a transient backend failure is retried
// on the next call instead of poisoning the client for its whole lifetime.
func (c *Client) ResolveOrgID(ctx context.Context) (string, error) {
	c.orgMu.Lock()
	defer c.orgMu.Unlock()
	if c.orgResolved {
		return c.orgID, nil
	}
	if c.hasOrgCfg {
		c.orgID = c.cfg.OrgID
		c.orgResolved = true
		return c.orgID, nil
	}
	payload, err := c.RequestJSON(ctx, "GET", "/api/organizations", nil, nil)
	if err != nil {
		return "", err
	}
	orgs, err := parseOrganizations(payload)
	if err != nil {
		return "", err
	}
	if len(orgs) == 1 {
		c.orgID = orgs[0]
		c.orgResolved = true
		return c.orgID, nil
	}
	if len(orgs) == 0 {
		return "", fmt.Errorf("could not determine organization identifier from organizations API")
	}
	sort.Strings(orgs)
	return "", fmt.Errorf("multiple organizations available (%s); set OO_ORG_ID explicitly", strings.Join(orgs, ", "))
}

// ListOrganizations returns the live set of org identifiers.
func (c *Client) ListOrganizations(ctx context.Context) ([]string, error) {
	orgs, _, err := c.ListOrganizationsWithRaw(ctx)
	return orgs, err
}

// ListOrganizationsWithRaw returns both the parsed org identifiers and the
// raw API payload (the include_raw option of list_organizations).
func (c *Client) ListOrganizationsWithRaw(ctx context.Context) ([]string, any, error) {
	payload, err := c.RequestJSON(ctx, "GET", "/api/organizations", nil, nil)
	if err != nil {
		return nil, nil, err
	}
	orgs, err := parseOrganizations(payload)
	if err != nil {
		return nil, payload, err
	}
	return orgs, payload, nil
}

func parseOrganizations(payload any) ([]string, error) {
	m, ok := payload.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("organizations API returned an unexpected payload")
	}
	list, ok := m["data"].([]any)
	if !ok {
		return nil, fmt.Errorf("organizations API returned no organization list")
	}
	out := []string{}
	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		idv := firstString(obj, "identifier", "name")
		if idv != "" {
			out = append(out, idv)
		}
	}
	return out, nil
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// formatHTTPError never reflects the raw upstream body; only a capped,
// flattened structured "message" is safe (S3 hardening).
func (c *Client) formatHTTPError(status int, body, path string) string {
	detail := sanitizeDetail(extractErrorMessage(body))
	switch status {
	case 401:
		if detail != "" {
			return detail
		}
		return "OpenObserve rejected the credentials with 401 Unauthorized."
	case 403:
		if detail != "" {
			return detail
		}
		return "OpenObserve rejected access with 403 Forbidden."
	case 404:
		if detail != "" {
			return "OpenObserve returned 404 Not Found: " + detail
		}
		if strings.Contains(path, "/dashboards/") {
			return "Requested dashboard was not found."
		}
		return "Requested OpenObserve API endpoint was not found."
	case 409:
		if detail != "" {
			return detail
		}
		return "OpenObserve reported a conflict for this request."
	case 429:
		if detail != "" {
			return detail
		}
		return "OpenObserve rate-limited the request."
	default:
		if detail != "" {
			return fmt.Sprintf("OpenObserve API returned HTTP %d: %s", status, detail)
		}
		return fmt.Sprintf("OpenObserve API returned HTTP %d.", status)
	}
}

func extractErrorMessage(body string) string {
	var payload any
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return ""
	}
	if m, ok := payload.(map[string]any); ok {
		if v, ok := m["message"].(string); ok {
			return v
		}
	}
	return ""
}

func sanitizeDetail(v string) string {
	if v == "" {
		return ""
	}
	clean := strings.Join(strings.Fields(v), " ")
	if len(clean) > 300 {
		clean = clean[:300] + "..."
	}
	return clean
}

// PublicErrorText mirrors Python public_error_text: project API errors keep a
// controlled message with a class-name prefix; anything else is reduced to its
// type name. Used by the tool dispatch layer.
func PublicErrorText(err error) string {
	if err == nil {
		return ""
	}
	if ae, ok := err.(*APIError); ok {
		return "APIError: " + safeAPIMessage(ae)
	}
	return fmt.Sprintf("%T", err)
}

// SafeToolErrorText is the message FastMCP puts after "Error executing tool
// <name>: " for stdio tool errors: a project APIError surfaces its sanitized
// message verbatim (str(exc) in Python, no class-name prefix); arbitrary
// exceptions are reduced to their type name so no raw body/stack leaks (S3).
func SafeToolErrorText(err error) string {
	if err == nil {
		return ""
	}
	if ae, ok := err.(*APIError); ok {
		return safeAPIMessage(ae)
	}
	return fmt.Sprintf("%T", err)
}

func safeAPIMessage(ae *APIError) string {
	m := ae.Message
	if len(m) > 500 {
		m = m[:500] + "..."
	}
	return m
}
