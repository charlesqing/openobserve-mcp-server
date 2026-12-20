// Package metrics implements a tiny, dependency-free Prometheus text-format
// metrics store. It deliberately avoids github.com/prometheus/client_golang
// to keep the binaries free of transitive dependencies: the build stays a
// single static executable with no network access needed to compile.
//
// Exposed series (all monotonic):
//
//	openobserve_mcp_tool_calls_total{tool,status}          counter
//	openobserve_mcp_tool_duration_seconds_{sum,count}{tool} summary
//	openobserve_mcp_tool_duration_seconds_avg{tool}          gauge
//	openobserve_mcp_http_requests_total{path,status}        counter
//	openobserve_mcp_http_duration_seconds_{sum,count}{path} summary
//	openobserve_mcp_http_duration_seconds_avg{path}          gauge
package metrics

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Default is the process-wide store used by both the tool layer and the
// HTTP server. stdio mode records into it too; the series are simply
// never rendered anywhere, which costs nothing measurable.
var Default = NewStore()

// Store is a thread-safe counter/duration accumulator.
type Store struct {
	mu       sync.Mutex
	counters map[string]float64 // label-joined key -> count
	seconds  map[string]float64 // label-joined key -> total seconds
}

// NewStore returns an empty store.
func NewStore() *Store {
	return &Store{
		counters: map[string]float64{},
		seconds:  map[string]float64{},
	}
}

func key(name string, labels map[string]string) string {
	if len(labels) == 0 {
		return name
	}
	parts := make([]string, 0, len(labels))
	for k, v := range labels {
		parts = append(parts, k+"=\""+escape(v)+"\"")
	}
	sort.Strings(parts)
	return name + "{" + strings.Join(parts, ",") + "}"
}

// escape applies Prometheus label-value escaping.
func escape(v string) string {
	r := strings.NewReplacer(`\`, `\\`, "\n", `\n`, `"`, `\"`)
	return r.Replace(v)
}

// IncCounter increments a counter by one.
func (s *Store) IncCounter(name string, labels map[string]string) {
	s.mu.Lock()
	s.counters[key(name, labels)]++
	s.mu.Unlock()
}

// ObserveDuration adds d to a duration summary (sum + count share labels).
func (s *Store) ObserveDuration(name string, labels map[string]string, d time.Duration) {
	k := key(name, labels)
	s.mu.Lock()
	s.seconds[k] += d.Seconds()
	s.counters[k+"_count"]++
	s.mu.Unlock()
}

// ObserveHTTPRequest records one HTTP request against a normalized path.
func (s *Store) ObserveHTTPRequest(path string, status int, d time.Duration) {
	labels := map[string]string{"path": path, "status": strconv.Itoa(status)}
	s.IncCounter("openobserve_mcp_http_requests_total", labels)
	s.ObserveDuration("openobserve_mcp_http_duration_seconds", map[string]string{"path": path}, d)
}

// Middleware wraps an http.Handler with request metrics. route is the
// normalized path template used as the label (e.g. "/mcp", "/healthz").
func (s *Store) Middleware(route string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		s.ObserveHTTPRequest(route, rec.status, time.Since(start))
	})
}

// statusRecorder captures the response status for metrics. For streamed
// responses the recorded status is the one written by the first WriteHeader,
// which is exactly what Prometheus should see.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.wroteHeader {
		return
	}
	r.status = code
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the underlying ResponseWriter.
// Without it, SetWriteDeadline on streaming handlers fails silently and the
// server-level WriteTimeout would cut long-lived streams.
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// Flush passes through so SSE streaming (e.g. Streamable HTTP responses)
// keeps working under the recorder.
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Render produces the Prometheus text exposition (content-type
// "text/plain; version=0.0.4"). Output is sorted for stable scrapes.
func (s *Store) Render() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	type series struct {
		name   string
		labels string // raw "{...}" fragment or ""
		typ    string
		help   string
	}

	// Collect sorted counter keys.
	cKeys := make([]string, 0, len(s.counters))
	for k := range s.counters {
		cKeys = append(cKeys, k)
	}
	sort.Strings(cKeys)

	var b strings.Builder
	declared := map[string]bool{}
	declare := func(base, typ, help string) {
		if !declared[base] {
			fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", base, help, base, typ)
			declared[base] = true
		}
	}

	// Counters, excluding summary _count keys (rendered with their family).
	for _, k := range cKeys {
		if strings.HasSuffix(k, "_count") && strings.Contains(k, "_duration_seconds") {
			continue
		}
		base, labels := splitKey(k)
		declare(base, "counter", "Monotonic counter.")
		fmt.Fprintf(&b, "%s%s %.0f\n", base, labels, s.counters[k])
	}

	// Duration summaries.
	for _, k := range cKeys {
		if !strings.HasSuffix(k, "_count") || !strings.Contains(k, "_duration_seconds") {
			continue
		}
		stem := strings.TrimSuffix(k, "_count") // "name{labels}"
		base, labels := splitKey(stem)
		declare(base, "summary", "Duration observations (sum/count).")
		count := s.counters[k]
		avg := 0.0
		if count > 0 {
			avg = s.seconds[stem] / count
		}
		declare(base+"_avg", "gauge", "Average duration in seconds.")
		fmt.Fprintf(&b, "%s_sum%s %s\n", base, labels, formatSeconds(s.seconds[stem]))
		fmt.Fprintf(&b, "%s_count%s %.0f\n", base, labels, count)
		fmt.Fprintf(&b, "%s_avg%s %s\n", base, labels, formatSeconds(avg))
	}
	return b.String()
}

// splitKey separates "name{labels}" into name and "{labels}".
func splitKey(k string) (string, string) {
	if i := strings.IndexByte(k, '{'); i >= 0 {
		return k[:i], k[i:]
	}
	return k, ""
}

func formatSeconds(v float64) string {
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// ContentType is the Prometheus text exposition content type.
const ContentType = "text/plain; version=0.0.4; charset=utf-8"
