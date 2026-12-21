package client

import (
	"context"
	"fmt"
	"strconv"
)

func qs(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	default:
		return fmt.Sprint(x)
	}
}

func q(pairs map[string]any) []queryParam {
	out := make([]queryParam, 0, len(pairs))
	for k, v := range pairs {
		out = append(out, queryParam{Key: k, Value: qs(v)})
	}
	return Q(mapFrom(out))
}

func mapFrom(params []queryParam) map[string]string {
	m := map[string]string{}
	for _, p := range params {
		m[p.Key] = p.Value
	}
	return m
}

func (c *Client) ListStreams(ctx context.Context, org, streamType, keyword, sort string, offset, limit int) (any, error) {
	path, err := c.OrgPath(ctx, "/api/{org_id}/streams", org, nil)
	if err != nil {
		return nil, err
	}
	key := "streams|" + path + "|" + streamType + "|" + keyword + "|" + sort + "|" + strconv.Itoa(offset) + "|" + strconv.Itoa(limit)
	return c.cachedMeta(ctx, key, func() (any, error) {
		return c.RequestJSON(ctx, "GET", path, q(map[string]any{
			"type": streamType, "keyword": keyword, "offset": offset, "limit": limit, "sort": sort,
		}), nil)
	})
}

func (c *Client) GetStreamSchema(ctx context.Context, org, streamName string) (any, error) {
	path, err := c.OrgPath(ctx, "/api/{org_id}/streams/{stream_name}/schema", org, map[string]string{"stream_name": streamName})
	if err != nil {
		return nil, err
	}
	return c.cachedMeta(ctx, "schema|"+path, func() (any, error) {
		return c.RequestJSON(ctx, "GET", path, nil, nil)
	})
}

func (c *Client) SearchSQL(ctx context.Context, org, sql string, start, end int64, offset, limit int, useCache bool, timeout *int) (any, error) {
	path, err := c.OrgPath(ctx, "/api/{org_id}/_search", org, nil)
	if err != nil {
		return nil, err
	}
	queryMap := map[string]string{
		"is_ui_histogram": "false", "is_multi_stream_search": "false", "validate": "false",
	}
	qb := map[string]any{
		"query": map[string]any{
			"sql": sql, "start_time": start, "end_time": end, "from": offset, "size": limit,
		},
		"use_cache": useCache,
	}
	if timeout != nil {
		qb["timeout"] = *timeout
	}
	return c.RequestJSON(ctx, "POST", path, Q(queryMap), qb)
}

func (c *Client) SearchAround(ctx context.Context, org, streamName string, key int64, size int, regions string, timeout *int) (any, error) {
	path, err := c.OrgPath(ctx, "/api/{org_id}/{stream_name}/_around", org, map[string]string{"stream_name": streamName})
	if err != nil {
		return nil, err
	}
	pairs := map[string]any{"key": key, "size": size}
	if regions != "" {
		pairs["regions"] = regions
	}
	if timeout != nil {
		pairs["timeout"] = *timeout
	}
	return c.RequestJSON(ctx, "GET", path, q(pairs), nil)
}

func (c *Client) SearchValues(ctx context.Context, org, streamName, fields string, start, end int64, offset, size int, filterQuery, keyword, regions string, timeout *int, noCount bool) (any, error) {
	path, err := c.OrgPath(ctx, "/api/{org_id}/{stream_name}/_values", org, map[string]string{"stream_name": streamName})
	if err != nil {
		return nil, err
	}
	pairs := map[string]any{
		"fields": fields, "size": size, "from": offset,
		"start_time": start, "end_time": end, "no_count": noCount,
	}
	if filterQuery != "" {
		pairs["filter"] = normalizeValuesFilter(filterQuery)
	}
	if keyword != "" {
		pairs["keyword"] = keyword
	}
	if regions != "" {
		pairs["regions"] = regions
	}
	if timeout != nil {
		pairs["timeout"] = *timeout
	}
	return c.RequestJSON(ctx, "GET", path, q(pairs), nil)
}

func (c *Client) ListDashboards(ctx context.Context, org, folder, title string, pageSize *int) (any, error) {
	path, err := c.OrgPath(ctx, "/api/{org_id}/dashboards", org, nil)
	if err != nil {
		return nil, err
	}
	pairs := map[string]any{}
	if folder != "" {
		pairs["folder"] = folder
	}
	if title != "" {
		pairs["title"] = title
	}
	if pageSize != nil {
		pairs["pageSize"] = *pageSize
	}
	var query []queryParam
	if len(pairs) > 0 {
		query = q(pairs)
	}
	return c.RequestJSON(ctx, "GET", path, query, nil)
}

func (c *Client) GetDashboard(ctx context.Context, org, dashboardID string) (any, error) {
	path, err := c.OrgPath(ctx, "/api/{org_id}/dashboards/{dashboard_id}", org, map[string]string{"dashboard_id": dashboardID})
	if err != nil {
		return nil, err
	}
	return c.RequestJSON(ctx, "GET", path, nil, nil)
}

func (c *Client) GetLatestTraces(ctx context.Context, org, streamName string, start, end int64, offset, size int, filterQuery string, timeout *int) (any, error) {
	path, err := c.OrgPath(ctx, "/api/{org_id}/{stream_name}/traces/latest", org, map[string]string{"stream_name": streamName})
	if err != nil {
		return nil, err
	}
	pairs := map[string]any{
		"from": offset, "size": size, "start_time": start, "end_time": end,
	}
	if filterQuery != "" {
		pairs["filter"] = filterQuery
	}
	if timeout != nil {
		pairs["timeout"] = *timeout
	}
	return c.RequestJSON(ctx, "GET", path, q(pairs), nil)
}
