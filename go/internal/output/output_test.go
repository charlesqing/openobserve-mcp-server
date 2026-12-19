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
