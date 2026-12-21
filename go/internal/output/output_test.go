package output

import "testing"

func TestBuildSearchRecords(t *testing.T) {
	raw := map[string]any{
		"hits": []any{
			map[string]any{"_timestamp": int64(1), "message": "hello", "level": "info"},
		},
		"total": 1, "took": 5,
	}
	res, err := BuildSearch("default", raw, "records", "generic", false)
	if err != nil {
		t.Fatal(err)
	}
	if res["hit_count"] != 1 {
		t.Errorf("hit_count = %v", res["hit_count"])
	}
	records, ok := res["records"].([]M)
	if !ok || len(records) != 1 {
		t.Fatalf("records = %#v", res["records"])
	}
	if records[0]["message"] != "hello" {
		t.Errorf("message = %v", records[0]["message"])
	}
	if _, exists := res["raw"]; exists {
		t.Error("raw should not be included when include_raw=false")
	}
}

func TestBuildSearchColumns(t *testing.T) {
	raw := map[string]any{
		"hits": []any{
			map[string]any{"_timestamp": int64(1), "message": "hello"},
		},
	}
	res, err := BuildSearch("default", raw, "columns", "generic", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res["columns"]; !ok {
		t.Error("columns missing")
	}
	if _, ok := res["rows"]; !ok {
		t.Error("rows missing")
	}
	if _, ok := res["records"]; ok {
		t.Error("records should not exist in columns format")
	}
}

func TestBuildSearchRejectsBadFormat(t *testing.T) {
	if _, err := BuildSearch("default", map[string]any{}, "bad", "generic", false); err == nil {
		t.Error("expected error for bad output_format")
	}
	if _, err := BuildSearch("default", map[string]any{}, "records", "bad", false); err == nil {
		t.Error("expected error for bad record_profile")
	}
}

func TestKubeProfileDropsFields(t *testing.T) {
	raw := map[string]any{
		"hits": []any{
			map[string]any{
				"_timestamp": int64(1), "message": "hello",
				"kubernetes_pod_ip": "1.2.3.4", "kubernetes_pod_labels_app": "web",
			},
		},
	}
	res, err := BuildSearch("default", raw, "records", "kubernetes_compact", false)
	if err != nil {
		t.Fatal(err)
	}
	rec := res["records"].([]M)[0]
	if _, ok := rec["kubernetes_pod_ip"]; ok {
		t.Error("kubernetes_pod_ip should be dropped")
	}
	if _, ok := rec["kubernetes_pod_labels_app"]; ok {
		t.Error("kubernetes_pod_labels_app should be dropped")
	}
	if rec["message"] != "hello" {
		t.Error("message should be preserved")
	}
}

func TestShapeRecordGenericSmallIsZeroCopy(t *testing.T) {
	hit := M{"_timestamp": int64(123), "message": "hello"}
	got := shapeRecord(hit, "generic")
	got["message"] = "mutated"
	if hit["message"] != "mutated" {
		t.Error("generic small record should reuse the original map (zero-copy)")
	}
}

func TestShapeRecordCompactFiltersNoise(t *testing.T) {
	hit := M{}
	for i := 0; i < 10; i++ {
		hit[string(rune('a'+i))] = i
	}
	hit["_timestamp"] = int64(123)
	hit["_p"] = "noise"
	got := shapeRecord(hit, "generic")
	if _, ok := got["_p"]; ok {
		t.Error("noisy field _p not filtered from compact record")
	}
	if got["_timestamp"] != int64(123) {
		t.Error("timestamp lost")
	}
}

func TestShapeRecordKubernetesProfile(t *testing.T) {
	hit := M{"_timestamp": int64(1), "message": "ok", "kubernetes_container_id": "abc", "kubernetes_pod_ip": "1.2.3.4"}
	got := shapeRecord(hit, "kubernetes_compact")
	if _, ok := got["kubernetes_container_id"]; ok {
		t.Error("kubernetes_container_id should be dropped")
	}
	if _, ok := got["kubernetes_pod_ip"]; ok {
		t.Error("kubernetes_pod_ip should be dropped")
	}
	if got["message"] != "ok" {
		t.Error("message should be preserved")
	}
}

func TestAggregateDoesNotMutateRaw(t *testing.T) {
	// shapeRecord's zero-copy fast path returns the original map. The aggregate
	// builder writes org_id onto each shaped record; that write must NOT leak
	// into the raw payload (includeRaw) which points at the same source maps.
	raw := M{"hits": []any{
		M{"_timestamp": int64(1), "message": "hello"},
	}}
	results := []OrgResult{{OrgID: "org-a", Raw: raw}}
	out, err := BuildSearchLogsAggregate([]string{"org-a"}, results, ErrorMap{}, "records", "generic", true)
	if err != nil {
		t.Fatalf("BuildSearchLogsAggregate: %v", err)
	}
	records := out["records"].([]M)
	if len(records) != 1 {
		t.Fatalf("records len = %d", len(records))
	}
	if records[0]["org_id"] != "org-a" {
		t.Errorf("record missing org_id: %#v", records[0])
	}
	// The raw payload returned to the client must be free of the
	// aggregate-injected org_id.
	byOrg := out["by_org"].([]M)
	hit := byOrg[0]["raw"].(M)["hits"].([]any)[0].(M)
	if _, polluted := hit["org_id"]; polluted {
		t.Errorf("raw payload was mutated: org_id leaked into source hit: %#v", hit)
	}
}
