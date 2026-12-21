package client

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/charlesqing/openobserve-mcp-server/internal/config"
)

func testConfig() *config.Config {
	return &config.Config{
		BaseURL: "https://example.com", OrgID: "default", AuthMode: "basic",
		Username: "alice", Password: "secret", TimeoutSeconds: 20, VerifySSL: true,
	}
}

func TestHTTPClientReused(t *testing.T) {
	c := New(testConfig())
	first := c.http
	if c.http != first {
		t.Error("http client was replaced")
	}
}

func TestResolveOrgIDCachesSuccess(t *testing.T) {
	cfg := testConfig()
	cfg.OrgID = ""
	cfg.AuthMode = "bearer"
	cfg.Token = "tok"
	c := New(cfg)
	// Inject a deterministic transport returning exactly one org.
	c.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusOK, `{"data":[{"identifier":"solo"}]}`), nil
	})
	first, err := c.ResolveOrgID(context.Background())
	if err != nil || first != "solo" {
		t.Fatalf("first ResolveOrgID = %q, %v", first, err)
	}
	// Make the transport fail; a cached success must not hit it again.
	c.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("network down")
	})
	second, err := c.ResolveOrgID(context.Background())
	if err != nil || second != "solo" {
		t.Fatalf("cached ResolveOrgID = %q, %v", second, err)
	}
}

func TestResolveOrgIDRetriesAfterFailure(t *testing.T) {
	cfg := testConfig()
	cfg.OrgID = ""
	cfg.AuthMode = "bearer"
	cfg.Token = "tok"
	c := New(cfg)
	call := 0
	c.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		call++
		if call == 1 {
			return nil, fmt.Errorf("transient failure")
		}
		return jsonResponse(http.StatusOK, `{"data":[{"identifier":"recovered"}]}`), nil
	})
	if _, err := c.ResolveOrgID(context.Background()); err == nil {
		t.Fatal("expected first ResolveOrgID to fail")
	}
	got, err := c.ResolveOrgID(context.Background())
	if err != nil || got != "recovered" {
		t.Fatalf("retry ResolveOrgID = %q, %v (calls=%d)", got, err, call)
	}
	if call != 2 {
		t.Errorf("expected 2 attempts, got %d", call)
	}
}

func TestResponseSizeLimitIsExplicit(t *testing.T) {
	c := New(testConfig())
	// Server declares an oversized Content-Length; client must fail fast with a
	// clear message, not truncate and report invalid JSON.
	c.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		resp := jsonResponse(http.StatusOK, `{}`)
		resp.ContentLength = (32 << 20) + 1
		return resp, nil
	})
	_, err := c.RequestJSON(context.Background(), "GET", "/api/x", nil, nil)
	ae, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected APIError, got %T: %v", err, err)
	}
	if !strings.Contains(ae.Message, "size limit") {
		t.Errorf("expected explicit size-limit error, got %q", ae.Message)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode:    status,
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
	}
}

func TestRequestJSONHonorsContextCancellation(t *testing.T) {
	c := New(testConfig())
	c.http.Timeout = 0 // disable the client-level timeout so only ctx can cancel
	canceled := make(chan struct{})
	c.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		select {
		case <-r.Context().Done():
			close(canceled)
			return nil, r.Context().Err()
		case <-time.After(5 * time.Second):
			return nil, fmt.Errorf("transport should have been canceled")
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	_, err := c.RequestJSON(ctx, "GET", "/api/x", nil, nil)
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("transport did not observe ctx cancellation")
	}
}

func TestSSLSkipConfig(t *testing.T) {
	cfg := testConfig()
	cfg.VerifySSL = false
	c := New(cfg)
	tr, ok := c.http.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("unexpected transport type %T", c.http.Transport)
	}
	if tr.TLSClientConfig == nil || !tr.TLSClientConfig.InsecureSkipVerify {
		t.Error("expected InsecureSkipVerify to be set when OO_VERIFY_SSL=false")
	}
}

func TestFormatHTTPErrorDoesNotLeakRawBody(t *testing.T) {
	c := New(testConfig())
	raw := `{"message":"bad","stack":"Traceback /app/secrets.py SELECT password FROM users","token":"SUPERSECRET"}`
	msg := c.formatHTTPError(500, raw, "/api/default/_search")
	for _, leak := range []string{"Traceback", "SELECT password", "SUPERSECRET"} {
		if strings.Contains(msg, leak) {
			t.Errorf("message leaked %q: %s", leak, msg)
		}
	}
	if !strings.Contains(msg, "bad") {
		t.Errorf("message missing structured detail: %s", msg)
	}
}

func TestFormatHTTPErrorCapped(t *testing.T) {
	c := New(testConfig())
	long := strings.Repeat("x", 1000)
	msg := c.formatHTTPError(500, `{"message":"`+long+`"}`, "/api/x")
	if len(msg) > 400 {
		t.Errorf("message too long: %d", len(msg))
	}
}

func TestNormalizeValuesFilter(t *testing.T) {
	got := normalizeValuesFilter("kubernetes_pod_namespace = 'litellm'")
	if got != "kubernetes_pod_namespace=litellm" {
		t.Errorf("got %q", got)
	}
}

func TestPublicErrorText(t *testing.T) {
	err := &APIError{StatusCode: 500, Message: "structured message", RawBody: "raw body with secrets"}
	text := PublicErrorText(err)
	if !strings.Contains(text, "structured message") || strings.Contains(text, "raw body") {
		t.Errorf("bad public error text: %s", text)
	}
}

func TestMultiOrgErrorCachedAndReadable(t *testing.T) {
	cfg := testConfig()
	cfg.OrgID = ""
	c := New(cfg)
	calls := 0
	c.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return jsonResponse(http.StatusOK, `{"data":[{"identifier":"abg"},{"identifier":"ad"}]}`), nil
	})
	for i := 0; i < 3; i++ {
		_, err := c.ResolveOrgID(context.Background())
		if err == nil {
			t.Fatal("expected multi-org error")
		}
		if !strings.Contains(err.Error(), "Available identifiers: abg, ad") {
			t.Errorf("error lost user-facing detail: %q", err.Error())
		}
		if !strings.Contains(SafeToolErrorText(err), "Set OO_ORG_ID") {
			t.Errorf("SafeToolErrorText degraded user error: %q", SafeToolErrorText(err))
		}
	}
	if calls != 1 {
		t.Errorf("multi-org outcome should be fetched once, got %d calls", calls)
	}
}

func TestResolveOrgIDConcurrentSingleflight(t *testing.T) {
	cfg := testConfig()
	cfg.OrgID = ""
	c := New(cfg)
	calls := 0
	release := make(chan struct{})
	c.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		<-release
		return jsonResponse(http.StatusOK, `{"data":[{"identifier":"solo"}]}`), nil
	})
	const n = 16
	results := make(chan string, n)
	for i := 0; i < n; i++ {
		go func() {
			id, _ := c.ResolveOrgID(context.Background())
			results <- id
		}()
	}
	// Give all goroutines time to converge on the in-flight call.
	time.Sleep(20 * time.Millisecond)
	close(release)
	for i := 0; i < n; i++ {
		if got := <-results; got != "solo" {
			t.Errorf("got org %q", got)
		}
	}
	if calls != 1 {
		t.Errorf("singleflight expected 1 upstream call, got %d", calls)
	}
}

func TestListOrganizationsWithRawTTLCache(t *testing.T) {
	c := New(testConfig())
	calls := 0
	c.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return jsonResponse(http.StatusOK, `{"data":[{"identifier":"default"}]}`), nil
	})
	for i := 0; i < 3; i++ {
		orgs, _, err := c.ListOrganizationsWithRaw(context.Background())
		if err != nil || len(orgs) != 1 || orgs[0] != "default" {
			t.Fatalf("call %d: orgs=%v err=%v", i, orgs, err)
		}
	}
	if calls != 1 {
		t.Errorf("TTL cache expected 1 upstream call, got %d", calls)
	}
}
