package main

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseTimeRange(t *testing.T) {
	now := time.Date(2026, 7, 27, 8, 0, 0, 0, time.UTC)
	got, err := ParseTimeRange("", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if got.End.Sub(got.Start) != time.Hour {
		t.Fatalf("default range = %s", got.End.Sub(got.Start))
	}
	_, err = ParseTimeRange(now.Add(-31*24*time.Hour).Format(time.RFC3339), now.Format(time.RFC3339), now)
	if err == nil {
		t.Fatal("expected 30 day limit error")
	}
}

func TestBuildFilterEscapesAndScopesNamespace(t *testing.T) {
	filter := buildFilter(QueryParams{
		Namespace:  "tenant-a",
		Domain:     `demo.example.com\" OR *`,
		UpstreamIP: `10.42.0.8\" OR *`,
		Keyword:    `/api/\"`,
	})
	if !strings.Contains(filter, `route_namespace:"tenant-a"`) {
		t.Fatalf("missing namespace scope: %s", filter)
	}
	if !strings.Contains(filter, `authority:"demo.example.com\\\" OR *"`) {
		t.Fatalf("domain is not quoted: %s", filter)
	}
	if !strings.Contains(filter, `upstream_ip:"10.42.0.8\\\" OR *"`) {
		t.Fatalf("upstream IP is not quoted: %s", filter)
	}
}

func TestBuildFilterScopesWorkload(t *testing.T) {
	filter := buildFilter(QueryParams{Namespace: "default", WorkloadKind: "Deployment", WorkloadName: "checkout"})
	if !strings.Contains(filter, `workload_kind:"Deployment"`) || !strings.Contains(filter, `workload_name:"checkout"`) {
		t.Fatalf("missing workload scope: %s", filter)
	}
}

func TestSearchRowsMatchesAnyFieldCaseInsensitively(t *testing.T) {
	rows := []map[string]any{
		{"pod_name": "Checkout-7d9", "upstream_ip": "10.42.0.8", "upstream_service": "checkout"},
		{"pod_name": "orders-5bc", "upstream_ip": "10.42.0.9", "upstream_service": "orders"},
	}
	if got := SearchRows(rows, "CHECKOUT", "pod_name", "upstream_ip", "upstream_service"); len(got) != 1 || got[0]["upstream_ip"] != "10.42.0.8" {
		t.Fatalf("unexpected search result: %#v", got)
	}
	if got := SearchRows(rows, "10.42.0.9", "pod_name", "upstream_ip", "upstream_service"); len(got) != 1 || got[0]["pod_name"] != "orders-5bc" {
		t.Fatalf("unexpected IP search result: %#v", got)
	}
}

func TestFoldRowsCombinesStatusCodes(t *testing.T) {
	rows := []map[string]any{
		{"authority": "demo.example.com", "status_code": "200", "requests": "8", "bytes_sent": "100"},
		{"authority": "demo.example.com", "status_code": "500", "requests": "2", "bytes_sent": "20"},
	}
	got := FoldRows(rows, "authority")
	if len(got) != 1 || number(got[0]["requests"]) != 10 || number(got[0]["errors"]) != 2 {
		t.Fatalf("unexpected fold result: %#v", got)
	}
	if number(got[0]["error_rate"]) != 0.2 {
		t.Fatalf("unexpected error rate: %#v", got[0]["error_rate"])
	}
}

func TestSanitizeStep(t *testing.T) {
	if got := sanitizeStep("5m | delete"); got != "5m" {
		t.Fatalf("unexpected step: %s", got)
	}
}

func TestBuildSeriesRows(t *testing.T) {
	rows := []map[string]any{
		{"_time": "2026-08-03T01:00:00Z", "protocol": "HTTP/1.1", "status_code": "200", "requests": "6", "bytes_received": "100", "bytes_sent": "200"},
		{"_time": "2026-08-03T01:00:00Z", "protocol": "HTTP/2", "status_code": "302", "requests": "2", "bytes_received": "20", "bytes_sent": "30"},
		{"_time": "2026-08-03T01:00:00Z", "protocol": "HTTP/3", "status_code": "500", "requests": "1", "bytes_received": "10", "bytes_sent": "40"},
		{"_time": "2026-08-03T01:00:00Z", "protocol": "TCP", "status_code": "0", "requests": "1", "bytes_received": "5", "bytes_sent": "5"},
	}
	httpsRows := []map[string]any{{"_time": "2026-08-03T01:00:00Z", "requests": "7"}}

	got := buildSeriesRows(rows, httpsRows, "5m")
	if len(got) != 1 {
		t.Fatalf("unexpected rows: %#v", got)
	}
	bucket := got[0]
	assertNumber(t, bucket, "requests_total", 10)
	assertNumber(t, bucket, "requests_http1", 6)
	assertNumber(t, bucket, "requests_http2", 2)
	assertNumber(t, bucket, "requests_http3", 1)
	assertNumber(t, bucket, "requests_https", 7)
	assertNumber(t, bucket, "traffic_bytes", 410)
	assertNumber(t, bucket, "bandwidth_bps", 410*8/300.0)
	assertNumber(t, bucket, "hits_total", 10)
	assertNumber(t, bucket, "hits_2xx", 6)
	assertNumber(t, bucket, "hits_3xx", 2)
	assertNumber(t, bucket, "hits_5xx", 1)
	assertNumber(t, bucket, "hits_other", 1)
	assertNumber(t, bucket, "hit_rate_total", 1)
	assertNumber(t, bucket, "hit_rate_2xx", .6)
	assertNumber(t, bucket, "hit_rate_other", .1)
}

func TestBuildSeriesRowsSortsBucketsAndKeepsHTTPSOverlap(t *testing.T) {
	rows := []map[string]any{
		{"_time": "2026-08-03T02:00:00Z", "protocol": "HTTP/2.0", "status_code": "404", "requests": 2},
		{"_time": "2026-08-03T01:00:00Z", "protocol": "HTTP/1.0", "status_code": "204", "requests": 1},
	}
	httpsRows := []map[string]any{{"_time": "2026-08-03T02:00:00Z", "requests": 2}}
	got := buildSeriesRows(rows, httpsRows, "30m")
	if len(got) != 2 || got[0]["_time"] != "2026-08-03T01:00:00Z" {
		t.Fatalf("buckets are not sorted: %#v", got)
	}
	assertNumber(t, got[1], "requests_total", 2)
	assertNumber(t, got[1], "requests_https", 2)
	assertNumber(t, got[1], "hits_4xx", 2)
}

func assertNumber(t *testing.T, row map[string]any, key string, want float64) {
	t.Helper()
	if got := number(row[key]); got != want {
		t.Fatalf("%s = %v, want %v; row=%#v", key, got, want, row)
	}
}

func TestSortRowsByTraffic(t *testing.T) {
	rows := []map[string]any{
		{"requests": 10, "bytes_sent": 1},
		{"requests": 1, "bytes_sent": 100},
	}
	SortRows(rows, "traffic")
	if number(rows[0]["bytes_sent"]) != 100 {
		t.Fatalf("unexpected order: %#v", rows)
	}
}

func TestWAFViewQueryAggregatesBeforePagination(t *testing.T) {
	params := QueryParams{Namespace: "tenant-a", Domain: "example.com", Status: "403", Keyword: "blocked", SourceIP: "192.0.2.1", Action: "block", MinAttacks: 10, Page: 2, PageSize: 20}
	query := buildWAFViewQuery(params, "events")
	for _, part := range []string{`log_type:"waf_event"`, `route_namespace:"tenant-a"`, `authority:"example.com"`, `status_code:"403"`, `path:~`, `source_ip:"192.0.2.1"`, `action:"block"`, `replace_regexp ("[^/]+$", "") at path`, `stats by (source_ip, authority, path) count() as attacks, min(_time) as start_time, max(_time) as time, uniq_values(rule_id) as rule_ids | filter attacks:>=10 | sort by (time desc)`, `offset 20 | limit 21`} {
		if !strings.Contains(query, part) {
			t.Fatalf("missing %s in %s", part, query)
		}
	}
	logs := buildWAFViewQuery(params, "logs")
	if !strings.Contains(logs, `sort by (_time desc) | offset 20 | limit 21`) || strings.Contains(logs, `filter attacks:`) {
		t.Fatal(logs)
	}
}

func TestCCViewQueryCountsTriggersAndPassesWithinNamespace(t *testing.T) {
	params := QueryParams{Namespace: "tenant-a", Domain: "example.com", SourceIP: "192.0.2.1", MinAttacks: 2, Page: 1, PageSize: 20}
	query := buildCCViewQuery(params, "events")
	for _, part := range []string{`log_type:"cc_event"`, `route_namespace:"tenant-a"`, `authority:"example.com"`, `source_ip:"192.0.2.1"`, `sum(trigger_count) as trigger_count`, `sum(pass_count) as pass_count`, `filter trigger_count:>=2`, `offset 0 | limit 21`} {
		if !strings.Contains(query, part) {
			t.Fatalf("missing %s in %s", part, query)
		}
	}
	rows := []map[string]any{{"_time": "now", "source_ip": "192.0.2.1", "trigger_count": 1, "pass_count": 0, "cookie": "secret"}}
	if _, ok := ccLogRows(rows)[0]["cookie"]; ok {
		t.Fatal("cookie leaked")
	}
}

func TestWAFViewRowsExposeOnlyDisplayFields(t *testing.T) {
	input := []map[string]any{{"_time": "now", "time": "now", "start_time": "earlier", "authority": "example.com", "path": "/blocked", "status_code": "403", "method": "POST", "source_ip": "192.0.2.1", "rule_id": "942100", "rule_ids": `["942100","932260"]`, "action": "block", "request_raw": "POST /blocked HTTP/2.0", "response_raw": "HTTP/2.0 403", "attacks": "8", "upstream_cluster": "private"}}
	logs := wafLogRows(input)
	events := wafEventRows(input)
	if logs[0]["method"] != "POST" || events[0]["attacks"] != "8" || events[0]["startTime"] != "earlier" {
		t.Fatalf("unexpected rows: %#v %#v", logs, events)
	}
	if logs[0]["sourceIp"] != "192.0.2.1" || logs[0]["ruleId"] != "942100" || logs[0]["requestRaw"] != "POST /blocked HTTP/2.0" || events[0]["sourceIp"] != "192.0.2.1" || !reflect.DeepEqual(events[0]["ruleIds"], []string{"942100", "932260"}) {
		t.Fatalf("missing WAF event fields: %#v %#v", logs, events)
	}
	if _, ok := logs[0]["upstream_cluster"]; ok {
		t.Fatal("log leaked upstream data")
	}
	if _, ok := events[0]["upstream_cluster"]; ok {
		t.Fatal("event leaked upstream data")
	}
}
