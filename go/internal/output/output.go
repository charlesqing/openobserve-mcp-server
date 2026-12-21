// Package output shapes raw OpenObserve responses into compact MCP tool results.
package output

import (
	"fmt"
	"sort"
	"strings"

	"github.com/charlesqing/openobserve-mcp-server/internal/client"
)

type M = map[string]any

func asMap(v any) M {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func asSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func intVal(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int64:
		return x, true
	case float64:
		return int64(x), true
	case string:
		var n int64
		_, err := fmt.Sscanf(x, "%d", &n)
		return n, err == nil
	default:
		return 0, false
	}
}

func nested(m M, key, sub string) any {
	inner := asMap(m[key])
	if inner == nil {
		return nil
	}
	return inner[sub]
}

func maybeRaw(result M, raw any, includeRaw bool, skipKey string) M {
	if includeRaw && (skipKey == "" || result[skipKey] != raw) {
		result["raw"] = raw
	}
	return result
}

// ---------- normalizers ----------

func normalizeOutputFormat(v string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(v))
	if s == "records" || s == "columns" {
		return s, nil
	}
	return "", client.NewUserError("output_format must be either 'records' or 'columns'")
}

func normalizeRecordProfile(v string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(v))
	if s == "generic" || s == "kubernetes_compact" {
		return s, nil
	}
	return "", client.NewUserError("record_profile must be either 'generic' or 'kubernetes_compact'")
}

var noisyFields = map[string]bool{"_p": true}
var noisyPrefixes = []string{"_partial"}
var kubeDropFields = map[string]bool{
	"kubernetes_container_id": true, "kubernetes_pod_ip": true,
	"kubernetes_pod_ips": true, "kubernetes_pod_node_name": true,
	"kubernetes_pod_owner": true,
}
var kubeDropPrefixes = []string{"kubernetes_pod_labels_"}

func hasPrefixAny(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// shapeRecord applies the record profile and noise filtering, preserving the
// original two-step semantics in one pass. The common generic profile with
// ≤8 fields (or no _timestamp) returns the original map untouched — zero
// allocation. This replaces applyProfile(summarizeSearchRecord(...)) which
// copied every record twice on large payloads.
func shapeRecord(hit M, profile string) M {
	_, hasTS := hit["_timestamp"]
	compact := hasTS && len(hit) > 8
	sparse := profile != "generic"

	if !compact && !sparse {
		return hit // zero-copy fast path (generic, small records)
	}
	out := make(M, len(hit))
	for k, v := range hit {
		if compact && (v == nil || noisyFields[k] || hasPrefixAny(k, noisyPrefixes)) {
			continue
		} // summarizeLogRecord only ran for compact records
		if sparse && (kubeDropFields[k] || hasPrefixAny(k, kubeDropPrefixes)) {
			continue
		}
		out[k] = v
	}
	return out
}

// shapeRecordOwned guarantees the returned map is an owned copy even on the
// zero-copy path. Callers that mutate the shaped record (e.g. injecting
// org_id) must use this variant: shapeRecord's fast path returns the original
// map from raw, so writing to it would leak into a retained raw payload.
func shapeRecordOwned(hit M, profile string) M {
	_, hasTS := hit["_timestamp"]
	if !hasTS || len(hit) <= 8 {
		out := make(M, len(hit))
		for k, v := range hit {
			out[k] = v
		}
		return shapeRecord(out, profile)
	}
	return shapeRecord(hit, profile)
}

func attachPayload(result M, records []M, format string) {
	if format == "records" {
		result["records"] = records
		return
	}
	columns, rows := toColumnar(records)
	result["columns"] = columns
	result["rows"] = rows
}

func toColumnar(records []M) ([]string, [][]any) {
	seen := map[string]bool{}
	columns := []string{}
	for _, rec := range records {
		for k := range rec {
			if !seen[k] {
				seen[k] = true
				columns = append(columns, k)
			}
		}
	}
	// Python preserves insertion order; Go maps are unordered. Sort for determinism.
	sort.Strings(columns)
	rows := make([][]any, 0, len(records))
	for _, rec := range records {
		row := make([]any, len(columns))
		for i, c := range columns {
			row[i] = rec[c]
		}
		rows = append(rows, row)
	}
	return columns, rows
}

func recordList(v any) []M {
	out := []M{}
	for _, item := range asSlice(v) {
		if m := asMap(item); m != nil {
			out = append(out, m)
		}
	}
	return out
}

// ---------- builders ----------

func BuildListStreams(org, streamType string, raw any, includeRaw bool) (M, error) {
	m := asMap(raw)
	items := asSlice(m["list"])
	streams := []M{}
	for _, it := range items {
		item := asMap(it)
		if item == nil {
			continue
		}
		streams = append(streams, M{
			"name": item["name"], "stream_type": item["stream_type"], "storage_type": item["storage_type"],
			"doc_num":      nested(item, "stats", "doc_num"),
			"doc_time_min": nested(item, "stats", "doc_time_min"),
			"doc_time_max": nested(item, "stats", "doc_time_max"),
		})
	}
	result := M{"org_id": org, "stream_type": streamType, "total": m["total"], "streams": streams}
	return maybeRaw(result, raw, includeRaw, ""), nil
}

func BuildStreamSchema(org, streamName string, raw any, fieldsLimit int, includeRaw bool) (M, error) {
	m := asMap(raw)
	fields := asSlice(m["schema"])
	// Mirror Python: preview_limit is the requested limit (or field count when
	// unset/non-positive). It is NOT clamped to len(fields); slicing clamps.
	previewLimit := len(fields)
	if fieldsLimit > 0 {
		previewLimit = fieldsLimit
	}
	sliceLimit := previewLimit
	if sliceLimit > len(fields) {
		sliceLimit = len(fields)
	}
	preview := []M{}
	for _, f := range fields[:sliceLimit] {
		if fm := asMap(f); fm != nil {
			preview = append(preview, M{"name": fm["name"], "type": fm["type"]})
		}
	}
	result := M{
		"org_id": org, "stream_name": streamName,
		"stream_type": m["stream_type"], "storage_type": m["storage_type"],
		"doc_num":      nested(m, "stats", "doc_num"),
		"doc_time_min": nested(m, "stats", "doc_time_min"),
		"doc_time_max": nested(m, "stats", "doc_time_max"),
		"field_count":  len(fields), "fields_limit": previewLimit, "fields_truncated": len(fields) > previewLimit,
		"fields_preview": preview,
	}
	return maybeRaw(result, raw, includeRaw, ""), nil
}

func BuildSearch(org string, raw any, format, profile string, includeRaw bool) (M, error) {
	normFormat, err := normalizeOutputFormat(format)
	if err != nil {
		return nil, err
	}
	normProfile, err := normalizeRecordProfile(profile)
	if err != nil {
		return nil, err
	}
	m := asMap(raw)
	hits := asSlice(m["hits"])
	records := []M{}
	for _, h := range hits {
		if hm := asMap(h); hm != nil {
			records = append(records, shapeRecord(hm, normProfile))
		}
	}
	result := M{
		"org_id": org, "took": m["took"], "total": m["total"],
		"scan_records": m["scan_records"], "cached_ratio": m["cached_ratio"],
		"hit_count": len(hits), "output_format": normFormat, "record_profile": normProfile,
	}
	attachPayload(result, records, normFormat)
	return maybeRaw(result, raw, includeRaw, ""), nil
}

func BuildSearchAround(org, streamName string, size int, raw any, format, profile string, includeRaw bool) (M, error) {
	normFormat, err := normalizeOutputFormat(format)
	if err != nil {
		return nil, err
	}
	normProfile, err := normalizeRecordProfile(profile)
	if err != nil {
		return nil, err
	}
	m := asMap(raw)
	hits := asSlice(m["hits"])
	records := []M{}
	for _, h := range hits {
		if hm := asMap(h); hm != nil {
			records = append(records, shapeRecord(hm, normProfile))
		}
	}
	result := M{
		"org_id": org, "stream_name": streamName, "requested_size": size,
		"hit_count": len(hits), "output_format": normFormat, "record_profile": normProfile,
	}
	attachPayload(result, records, normFormat)
	return maybeRaw(result, raw, includeRaw, ""), nil
}

func BuildSearchValues(org, streamName, fields string, raw any, includeRaw bool) (M, error) {
	m := asMap(raw)
	hits := asSlice(m["hits"])
	results := []M{}
	for _, h := range hits {
		hm := asMap(h)
		if hm == nil {
			continue
		}
		values := []M{}
		for _, v := range asSlice(hm["values"]) {
			if vm := asMap(v); vm != nil {
				values = append(values, M{"value": vm["zo_sql_key"], "count": vm["zo_sql_num"]})
			}
		}
		results = append(results, M{"field": hm["field"], "values": values})
	}
	result := M{
		"org_id": org, "stream_name": streamName, "fields": fields,
		"took": m["took"], "total": m["total"], "results": results,
	}
	return maybeRaw(result, raw, includeRaw, ""), nil
}

func BuildListDashboards(org string, raw any, includeRaw bool) (M, error) {
	m := asMap(raw)
	items := asSlice(m["dashboards"])
	result := M{"org_id": org, "count": len(items), "dashboards": items}
	return maybeRaw(result, raw, includeRaw, ""), nil
}

func BuildGetDashboard(org, id string, raw any, includeRaw bool) (M, error) {
	result := M{"org_id": org, "dashboard_id": id, "dashboard": raw}
	return maybeRaw(result, raw, includeRaw, "dashboard"), nil
}

func BuildLatestTraces(org, streamName string, raw any, includeRaw bool) (M, error) {
	traces := []M{}
	if m := asMap(raw); m != nil {
		for _, key := range []string{"traces", "hits", "data"} {
			if list := asSlice(m[key]); list != nil {
				traces = recordList(list)
				break
			}
		}
	} else if list := asSlice(raw); list != nil {
		traces = recordList(list)
	}
	result := M{"org_id": org, "stream_name": streamName, "count": len(traces), "traces": traces}
	return maybeRaw(result, raw, includeRaw, ""), nil
}

// ---------- aggregate builders ----------

type OrgResult struct {
	OrgID string
	Raw   any
}

type ErrorMap = map[string]string

func BuildListStreamsAggregate(orgIDs []string, results []OrgResult, errs ErrorMap, streamType string, includeRaw bool) M {
	totalStreams := int64(0)
	merged := []M{}
	byOrg := []M{}
	for _, r := range results {
		m := asMap(r.Raw)
		items := asSlice(m["list"])
		total := m["total"]
		if n, ok := intVal(total); ok {
			totalStreams += n
		}
		entry := M{"org_id": r.OrgID, "total": total, "count": len(items)}
		if includeRaw {
			entry["raw"] = r.Raw
		}
		byOrg = append(byOrg, entry)
		for _, it := range items {
			item := asMap(it)
			if item == nil {
				continue
			}
			merged = append(merged, M{
				"org_id": r.OrgID, "name": item["name"], "stream_type": item["stream_type"],
				"storage_type": item["storage_type"],
				"doc_num":      nested(item, "stats", "doc_num"),
				"doc_time_min": nested(item, "stats", "doc_time_min"),
				"doc_time_max": nested(item, "stats", "doc_time_max"),
			})
		}
	}
	return M{
		"aggregate": true, "stream_type": streamType,
		"org_count": len(orgIDs), "success_count": len(results), "error_count": len(errs),
		"total_streams": totalStreams, "stream_count": len(merged),
		"streams": merged, "errors": errs, "by_org": byOrg,
	}
}

func BuildSearchLogsAggregate(orgIDs []string, results []OrgResult, errs ErrorMap, format, profile string, includeRaw bool) (M, error) {
	normFormat, err := normalizeOutputFormat(format)
	if err != nil {
		return nil, err
	}
	normProfile, err := normalizeRecordProfile(profile)
	if err != nil {
		return nil, err
	}
	totalHits, totalScan := int64(0), int64(0)
	tookValues := []int64{}
	merged := []M{}
	byOrg := []M{}
	for _, r := range results {
		m := asMap(r.Raw)
		hits := asSlice(m["hits"])
		orgTotal := int64(0)
		if n, ok := intVal(m["total"]); ok {
			orgTotal, totalHits = n, totalHits+n
		}
		if n, ok := intVal(m["scan_records"]); ok {
			totalScan += n
		}
		if n, ok := intVal(m["took"]); ok {
			tookValues = append(tookValues, n)
		}
		records := []M{}
		for _, h := range hits {
			if hm := asMap(h); hm != nil {
				rec := shapeRecordOwned(hm, normProfile)
				rec["org_id"] = r.OrgID
				records = append(records, rec)
			}
		}
		merged = append(merged, records...)
		entry := M{"org_id": r.OrgID, "took": m["took"], "total": orgTotal, "hit_count": len(hits)}
		if includeRaw {
			entry["raw"] = r.Raw
		}
		byOrg = append(byOrg, entry)
	}
	result := M{
		"aggregate": true, "org_count": len(orgIDs), "success_count": len(results), "error_count": len(errs),
		"total_hits": totalHits, "scan_records": totalScan,
		"took_ms_max": maxOf(tookValues), "took_ms_sum": sumOf(tookValues),
		"hit_count": len(merged), "output_format": normFormat, "record_profile": normProfile,
		"errors": errs, "by_org": byOrg,
	}
	attachPayload(result, merged, normFormat)
	return result, nil
}

func maxOf(v []int64) any {
	if len(v) == 0 {
		return nil
	}
	m := v[0]
	for _, x := range v[1:] {
		if x > m {
			m = x
		}
	}
	return m
}

func sumOf(v []int64) int64 {
	var s int64
	for _, x := range v {
		s += x
	}
	return s
}
