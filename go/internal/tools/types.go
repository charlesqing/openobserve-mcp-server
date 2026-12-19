// Package tools registers the 11 read-only OpenObserve MCP tools.
package tools

// Input structs mirror the Python tool signatures. json tags map to MCP argument names.

type ListStreamsInput struct {
	StreamType string `json:"stream_type,omitempty" jsonschema:"stream type, default logs"`
	Keyword    string `json:"keyword,omitempty" jsonschema:"stream name keyword filter"`
	Offset     int    `json:"offset,omitempty" jsonschema:"pagination offset"`
	Limit      int    `json:"limit,omitempty" jsonschema:"page size"`
	Sort       string `json:"sort,omitempty" jsonschema:"sort field"`
	IncludeRaw bool   `json:"include_raw,omitempty" jsonschema:"include raw upstream response"`
	OrgID      string `json:"org_id,omitempty" jsonschema:"target organization id"`
}

type GetStreamSchemaInput struct {
	StreamName  string `json:"stream_name" jsonschema:"stream name"`
	FieldsLimit int    `json:"fields_limit,omitempty" jsonschema:"max fields in preview"`
	IncludeRaw  bool   `json:"include_raw,omitempty" jsonschema:"include raw upstream response"`
	OrgID       string `json:"org_id,omitempty" jsonschema:"target organization id"`
}

type SearchLogsInput struct {
	SQL           string `json:"sql" jsonschema:"OpenObserve SQL query"`
	StartTime     int64  `json:"start_time" jsonschema:"start unix timestamp (s/ms/us/ns)"`
	EndTime       int64  `json:"end_time" jsonschema:"end unix timestamp (s/ms/us/ns)"`
	Limit         int    `json:"limit,omitempty" jsonschema:"API page size"`
	Offset        int    `json:"offset,omitempty" jsonschema:"pagination offset"`
	UseCache      bool   `json:"use_cache,omitempty" jsonschema:"use query cache"`
	Timeout       *int   `json:"timeout,omitempty" jsonschema:"query timeout seconds"`
	OutputFormat  string `json:"output_format,omitempty" jsonschema:"records or columns"`
	RecordProfile string `json:"record_profile,omitempty" jsonschema:"generic or kubernetes_compact"`
	IncludeRaw    bool   `json:"include_raw,omitempty" jsonschema:"include raw upstream response"`
	OrgID         string `json:"org_id,omitempty" jsonschema:"target organization id"`
}

type SearchAroundInput struct {
	StreamName    string `json:"stream_name" jsonschema:"stream name"`
	Key           int64  `json:"key" jsonschema:"anchor log timestamp"`
	Size          int    `json:"size,omitempty" jsonschema:"number of surrounding records"`
	Regions       string `json:"regions,omitempty" jsonschema:"regions filter"`
	Timeout       *int   `json:"timeout,omitempty" jsonschema:"query timeout seconds"`
	OutputFormat  string `json:"output_format,omitempty" jsonschema:"records or columns"`
	RecordProfile string `json:"record_profile,omitempty" jsonschema:"generic or kubernetes_compact"`
	IncludeRaw    bool   `json:"include_raw,omitempty" jsonschema:"include raw upstream response"`
	OrgID         string `json:"org_id,omitempty" jsonschema:"target organization id"`
}

type SearchValuesInput struct {
	StreamName  string `json:"stream_name" jsonschema:"raw stream name"`
	Fields      string `json:"fields" jsonschema:"comma-separated fields"`
	StartTime   int64  `json:"start_time" jsonschema:"start unix timestamp"`
	EndTime     int64  `json:"end_time" jsonschema:"end unix timestamp"`
	Size        int    `json:"size,omitempty" jsonschema:"result size"`
	Offset      int    `json:"offset,omitempty" jsonschema:"pagination offset"`
	FilterQuery string `json:"filter_query,omitempty" jsonschema:"OpenObserve _values filter syntax"`
	Keyword     string `json:"keyword,omitempty" jsonschema:"keyword filter"`
	Regions     string `json:"regions,omitempty" jsonschema:"regions filter"`
	Timeout     *int   `json:"timeout,omitempty" jsonschema:"query timeout seconds"`
	NoCount     bool   `json:"no_count,omitempty" jsonschema:"skip counting"`
	IncludeRaw  bool   `json:"include_raw,omitempty" jsonschema:"include raw upstream response"`
	OrgID       string `json:"org_id,omitempty" jsonschema:"target organization id"`
}

type ListDashboardsInput struct {
	Folder     string `json:"folder,omitempty" jsonschema:"folder filter"`
	Title      string `json:"title,omitempty" jsonschema:"title filter"`
	PageSize   *int   `json:"page_size,omitempty" jsonschema:"page size"`
	IncludeRaw bool   `json:"include_raw,omitempty" jsonschema:"include raw upstream response"`
	OrgID      string `json:"org_id,omitempty" jsonschema:"target organization id"`
}

type GetDashboardInput struct {
	DashboardID string `json:"dashboard_id" jsonschema:"dashboard id"`
	IncludeRaw  bool   `json:"include_raw,omitempty" jsonschema:"include raw upstream response"`
	OrgID       string `json:"org_id,omitempty" jsonschema:"target organization id"`
}

type GetLatestTracesInput struct {
	StreamName  string `json:"stream_name" jsonschema:"trace stream name"`
	StartTime   int64  `json:"start_time" jsonschema:"start unix timestamp"`
	EndTime     int64  `json:"end_time" jsonschema:"end unix timestamp"`
	Size        int    `json:"size,omitempty" jsonschema:"result size"`
	Offset      int    `json:"offset,omitempty" jsonschema:"pagination offset"`
	FilterQuery string `json:"filter_query,omitempty" jsonschema:"trace filter"`
	Timeout     *int   `json:"timeout,omitempty" jsonschema:"query timeout seconds"`
	IncludeRaw  bool   `json:"include_raw,omitempty" jsonschema:"include raw upstream response"`
	OrgID       string `json:"org_id,omitempty" jsonschema:"target organization id"`
}

type ListStreamsAggregateInput struct {
	OrgIDs     string `json:"org_ids,omitempty" jsonschema:"comma-separated org ids"`
	AllOrgs    bool   `json:"all_orgs,omitempty" jsonschema:"query all live organizations"`
	StreamType string `json:"stream_type,omitempty" jsonschema:"stream type"`
	Keyword    string `json:"keyword,omitempty" jsonschema:"keyword filter"`
	Offset     int    `json:"offset,omitempty" jsonschema:"pagination offset"`
	Limit      int    `json:"limit,omitempty" jsonschema:"page size"`
	Sort       string `json:"sort,omitempty" jsonschema:"sort field"`
	IncludeRaw bool   `json:"include_raw,omitempty" jsonschema:"include raw upstream response"`
}

type SearchLogsAggregateInput struct {
	SQL           string `json:"sql" jsonschema:"OpenObserve SQL query"`
	StartTime     int64  `json:"start_time" jsonschema:"start unix timestamp"`
	EndTime       int64  `json:"end_time" jsonschema:"end unix timestamp"`
	OrgIDs        string `json:"org_ids,omitempty" jsonschema:"comma-separated org ids"`
	AllOrgs       bool   `json:"all_orgs,omitempty" jsonschema:"query all live organizations"`
	Limit         int    `json:"limit,omitempty" jsonschema:"API page size"`
	Offset        int    `json:"offset,omitempty" jsonschema:"pagination offset"`
	UseCache      bool   `json:"use_cache,omitempty" jsonschema:"use query cache"`
	Timeout       *int   `json:"timeout,omitempty" jsonschema:"query timeout seconds"`
	OutputFormat  string `json:"output_format,omitempty" jsonschema:"records or columns"`
	RecordProfile string `json:"record_profile,omitempty" jsonschema:"generic or kubernetes_compact"`
	IncludeRaw    bool   `json:"include_raw,omitempty" jsonschema:"include raw upstream response"`
}

type ListOrganizationsInput struct {
	IncludeRaw bool `json:"include_raw,omitempty" jsonschema:"include raw upstream response"`
}
