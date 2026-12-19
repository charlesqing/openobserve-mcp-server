package client

import (
	"regexp"
	"strings"
)

// Go's regexp has no backreferences, so capture both quote chars and compare
// them explicitly (equivalent to Python's \2 in _SIMPLE_VALUES_FILTER_RE).
var simpleValuesFilterRE = regexp.MustCompile(`^\s*([A-Za-z0-9_.-]+)\s*=\s*(['"])([^\s'"]+)(['"])\s*$`)

// normalizeValuesFilter mirrors _normalize_values_filter_query: field='value' -> field=value.
func normalizeValuesFilter(filter string) string {
	trimmed := strings.TrimSpace(filter)
	m := simpleValuesFilterRE.FindStringSubmatch(trimmed)
	if m == nil {
		return trimmed
	}
	field, openingQuote, value, closingQuote := m[1], m[2], m[3], m[4]
	if openingQuote != closingQuote {
		return trimmed
	}
	return field + "=" + value
}
