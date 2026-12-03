// SPDX-FileCopyrightText: Copyright (c) 2026, NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvfleetint

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

const (
	securityPath      = "/v1/reports/security/vulnerabilities"
	testSecurityCVE   = "CVE-2025-23301"
	testSecurityZone  = "a47a5774-c16b-4020-bd4b-ba19979371d6"
	testSecurityGroup = "d1a22acc-6ec9-481c-b661-e283f35822d9"
)

// securityClient exercises the configured client and generated bindings without a network dependency.
func securityClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	httpClient := &http.Client{Transport: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		if err := request.Context().Err(); err != nil {
			return nil, err
		}
		recorder := httptest.NewRecorder()
		handler(recorder, request)
		return recorder.Result(), nil
	})}
	client, err := NewClient("https://fleet.example.com", "test-key", WithHTTPClient(httpClient))
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestGetSecurityReportJSON(t *testing.T) {
	const body = `{"hasMore":true,"page":1,"pageSize":2,"total":7,"futureField":null,
"summary":{"affectedNodes":11,"totalNodes":99,"distinctComponentCount":2,"severityCounts":{"critical":1,"high":2,"medium":3,"low":1}},
"vulnerabilities":[{"vulnerability":"CVE-2025-23301","vulnerabilityUrl":"https://example.com/advisory","severity":"HIGH","component":"gpuDriver","affectedNodes":5,"fixVersions":[],"description":null},{"description":"GPU firmware","severity":"CRITICAL","component":"vbios","fixVersions":["v2","v3"]}]}`
	page, pageSize := 1, 2
	filters := SecurityReportFilters{
		ComputeZoneIDs:      []string{testSecurityZone},
		NodeGroupIDs:        []string{testSecurityGroup},
		GPUTypes:            []string{"GPU+1", "H100, 80GB"},
		Severities:          []SecuritySeverity{SecuritySeverityCritical, SecuritySeverityHigh},
		ComponentTypes:      []VulnerabilityComponent{VulnerabilityComponentGPUDriver, VulnerabilityComponentVBIOS},
		VulnerabilitySearch: " CVE-2025 ",
	}
	want := url.Values{
		"computeZoneIds":      {testSecurityZone},
		"nodeGroupIds":        {testSecurityGroup},
		"gpuTypes":            {"GPU+1", "H100, 80GB"},
		"severities":          {"CRITICAL", "HIGH"},
		"componentTypes":      {"gpuDriver", "vbios"},
		"vulnerabilitySearch": {"CVE-2025"},
		"sortBy":              {"affectedNodes"},
		"order":               {"asc"},
		"page":                {"1"},
		"pageSize":            {"2"},
		"format":              {"json"},
	}
	requests := 0
	client := securityClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodGet || r.URL.Path != securityPath || r.Header.Get("Accept") != "application/json" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("unexpected request %s %s, headers %v", r.Method, r.URL, r.Header)
		}
		if got := r.URL.Query(); !reflect.DeepEqual(got, want) {
			t.Errorf("query = %v, want %v", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	})
	report, err := client.GetSecurityReport(t.Context(), SecurityReportOptions{SecurityReportFilters: filters, Page: &page, PageSize: &pageSize, SortBy: SecurityReportSortByAffectedNodes, Order: SecurityReportOrderAsc})
	if err != nil {
		t.Fatal(err)
	}
	info := report.PageInfo()
	if requests != 1 || info.Page != 1 || info.PageSize != 2 || info.Total != 7 || info.HasMore == nil || !*info.HasMore || string(info.RawJSON) != body {
		t.Fatalf("page = %+v, requests = %d", info, requests)
	}
	wantSummary := SecurityVulnerabilitySummary{
		AffectedNodes: 11, TotalNodes: 99, DistinctComponentCount: 2,
		SeverityCounts: VulnerabilitySeverityCounts{Critical: 1, High: 2, Medium: 3, Low: 1},
	}
	if report.Summary != wantSummary {
		t.Fatalf("summary = %#v, want %#v", report.Summary, wantSummary)
	}
	description := "GPU firmware"
	wantRows := []SecurityVulnerability{
		{
			Vulnerability:    testSecurityCVE,
			VulnerabilityURL: "https://example.com/advisory",
			Severity:         SecuritySeverityHigh,
			Component:        VulnerabilityComponentGPUDriver,
			AffectedNodes:    5,
			FixVersions:      []string{},
		},
		{
			Severity:    SecuritySeverityCritical,
			Component:   VulnerabilityComponentVBIOS,
			Description: &description,
			FixVersions: []string{"v2", "v3"},
		},
	}
	if !reflect.DeepEqual(report.Vulnerabilities, wantRows) {
		t.Fatalf("rows = %#v, want %#v", report.Vulnerabilities, wantRows)
	}
}

func TestSecurityNativeCSV(t *testing.T) {
	const csvBody = "CVE,Fix Version\r\nCVE-2025-23301,\"fix one\nfix two\"\r\n"
	for _, machines := range []bool{false, true} {
		path := securityPath
		if machines {
			path += "/" + testSecurityCVE + "/nodes"
		}
		t.Run(path, func(t *testing.T) {
			filters := SecurityReportFilters{
				ComputeZoneIDs:      []string{testSecurityZone},
				NodeGroupIDs:        []string{testSecurityGroup},
				GPUTypes:            []string{"type one", "type two"},
				Severities:          []SecuritySeverity{SecuritySeverityCritical},
				ComponentTypes:      []VulnerabilityComponent{VulnerabilityComponentVBIOS},
				VulnerabilitySearch: "23301",
			}
			query := url.Values{
				"format":              {"csv"},
				"computeZoneIds":      {testSecurityZone},
				"nodeGroupIds":        {testSecurityGroup},
				"gpuTypes":            {"type one", "type two"},
				"severities":          {"CRITICAL"},
				"componentTypes":      {"vbios"},
				"vulnerabilitySearch": {"23301"},
			}
			if !machines {
				query.Set("sortBy", "severity")
				query.Set("order", "desc")
			}
			client := securityClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != path || !reflect.DeepEqual(r.URL.Query(), query) || r.Header.Get("Accept") != "text/csv" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				w.Header().Set("Content-Type", "text/csv; charset=utf-8")
				_, _ = io.WriteString(w, csvBody)
			})
			var got []byte
			var err error
			if machines {
				got, err = client.GetSecurityAffectedMachinesCSV(t.Context(), testSecurityCVE, filters)
			} else {
				var result SecurityReport
				result, err = client.GetSecurityReport(t.Context(), SecurityReportOptions{SecurityReportFilters: filters, Format: ReportFormatCSV, SortBy: SecurityReportSortBySeverity, Order: SecurityReportOrderDesc})
				got = result.RawCSV
			}
			if err != nil || string(got) != csvBody {
				t.Fatalf("CSV = %q, error = %v", got, err)
			}
		})
	}
}

func TestSecurityReportValidation(t *testing.T) {
	negative, zero, large, overflow := -1, 0, 101, math.MaxInt
	tests := []struct {
		options SecurityReportOptions
		key     string
	}{
		{SecurityReportOptions{Page: &negative}, "page"},
		{SecurityReportOptions{Page: &overflow}, "page"},
		{SecurityReportOptions{PageSize: &large}, "pageSize"},
		{SecurityReportOptions{PageSize: &zero}, "pageSize"},
		{SecurityReportOptions{SortBy: "description"}, "sortBy"},
		{SecurityReportOptions{Order: "sideways"}, "order"},
		{SecurityReportOptions{Format: "yaml"}, "format"},
		{SecurityReportOptions{SecurityReportFilters: SecurityReportFilters{Severities: []SecuritySeverity{"high"}}}, "severities"},
		{SecurityReportOptions{SecurityReportFilters: SecurityReportFilters{ComponentTypes: []VulnerabilityComponent{"CUDA"}}}, "componentTypes"},
		{SecurityReportOptions{SecurityReportFilters: SecurityReportFilters{NodeGroupIDs: []string{"group"}}}, "nodeGroupIds"},
		{SecurityReportOptions{SecurityReportFilters: SecurityReportFilters{ComputeZoneIDs: []string{"zone"}}}, "computeZoneIds"},
		{SecurityReportOptions{SecurityReportFilters: SecurityReportFilters{GPUTypes: []string{" "}}}, "gpuTypes"},
		{SecurityReportOptions{SecurityReportFilters: SecurityReportFilters{GPUTypes: make([]string, 101)}}, "gpuTypes"},
		{SecurityReportOptions{SecurityReportFilters: SecurityReportFilters{VulnerabilitySearch: strings.Repeat("界", 129)}}, "vulnerabilitySearch"},
	}
	client := securityClient(t, func(http.ResponseWriter, *http.Request) { t.Fatal("invalid input reached transport") })
	for _, test := range tests {
		_, err := client.GetSecurityReport(t.Context(), test.options)
		var option *InvalidOptionError
		if !errors.As(err, &option) || option.Option != test.key {
			t.Errorf("%s: got %v", test.key, err)
		}
	}
	for _, opts := range []SecurityReportOptions{{Format: ReportFormatCSV, Page: &zero}, {Format: ReportFormatCSV, PageSize: &large}} {
		if _, err := client.GetSecurityReport(t.Context(), opts); err == nil {
			t.Errorf("accepted CSV pagination %+v", opts)
		}
	}
	for _, id := range []string{"", "23301", "cve-2025-23301", "CVE-2025-123", "CVE-2025-1234/nodes", "CVE-2025-" + strings.Repeat("1", 56)} {
		_, err := client.GetSecurityAffectedMachinesCSV(t.Context(), id, SecurityReportFilters{})
		assertReportOptionError(t, err, "vulnerability", id)
	}
	if _, err := client.GetSecurityAffectedMachinesCSV(t.Context(), testSecurityCVE, SecurityReportFilters{GPUTypes: []string{""}}); err == nil {
		t.Fatal("accepted empty GPU type")
	}
	if err := (SecurityReportFilters{VulnerabilitySearch: strings.Repeat("界", 128)}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSecurityReportResponseErrors(t *testing.T) {
	for _, tc := range []struct {
		status          int
		mediaType, body string
		machines        bool
		format          ReportFormat
	}{
		{400, "application/json", `{"error":"bad filter","details":"invalid group"}`, false, ReportFormatJSON},
		{404, "application/json", `{"error":"not found"}`, true, ReportFormatCSV},
		{200, "application/json", `{"total":3}`, false, ReportFormatJSON},
		{200, "application/json", `{"vulnerabilities":{}}`, false, ReportFormatJSON},
		{200, "text/html", "<html>", false, ReportFormatCSV},
		{200, "application/json", "{}", true, ReportFormatCSV},
	} {
		client := securityClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", tc.mediaType)
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		})
		var err error
		if tc.machines {
			_, err = client.GetSecurityAffectedMachinesCSV(t.Context(), testSecurityCVE, SecurityReportFilters{})
		} else {
			_, err = client.GetSecurityReport(t.Context(), SecurityReportOptions{Format: tc.format})
		}
		if err == nil {
			t.Fatalf("accepted %d %s", tc.status, tc.body)
		}
		if tc.status != 200 {
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != tc.status || apiErr.Message == "" {
				t.Errorf("wanted API error, got %v", err)
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	client := securityClient(t, func(http.ResponseWriter, *http.Request) {})
	_, err := client.GetSecurityReport(ctx, SecurityReportOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled request returned %v", err)
	}
}

// TestCountSecurityVulnerabilities checks that only the count mode and the selected filters reach the API.
func TestCountSecurityVulnerabilities(t *testing.T) {
	const body = "{\n  \"total\": 12345\n}\n"
	filters := SecurityReportFilters{
		ComputeZoneIDs:      []string{testSecurityZone},
		NodeGroupIDs:        []string{testSecurityGroup},
		GPUTypes:            []string{"H100", "H200"},
		Severities:          []SecuritySeverity{SecuritySeverityCritical, SecuritySeverityHigh},
		ComponentTypes:      []VulnerabilityComponent{VulnerabilityComponentGPUDriver, VulnerabilityComponentVBIOS},
		VulnerabilitySearch: " CVE-2025 ",
	}
	want := url.Values{
		"countOnly":           {"true"},
		"computeZoneIds":      {testSecurityZone},
		"nodeGroupIds":        {testSecurityGroup},
		"gpuTypes":            {"H100", "H200"},
		"severities":          {"CRITICAL", "HIGH"},
		"componentTypes":      {"gpuDriver", "vbios"},
		"vulnerabilitySearch": {"CVE-2025"},
	}
	var calls int
	client := securityClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.URL.Path != securityPath || r.Header.Get("Accept") != "application/json" {
			t.Errorf("unexpected count request %s %s, Accept %q", r.Method, r.URL, r.Header.Get("Accept"))
		}
		if got := r.URL.Query(); !reflect.DeepEqual(got, want) {
			t.Errorf("count query = %v, want %v", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	})
	result, err := client.CountSecurityVulnerabilities(t.Context(), filters)
	if err != nil || result.Total != 12345 || string(result.RawJSON) != body || calls != 1 {
		t.Fatalf("count = %+v, calls = %d, error = %v", result, calls, err)
	}
	_, err = client.CountSecurityVulnerabilities(t.Context(), SecurityReportFilters{Severities: []SecuritySeverity{"invalid"}})
	assertReportOptionError(t, err, "severities", "invalid")
	if calls != 1 {
		t.Fatal("invalid count filters reached the transport")
	}
}

// TestSecurityCountResponse distinguishes a valid zero from a malformed or normal page response.
func TestSecurityCountResponse(t *testing.T) {
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{`{"total":0}`, true},
		{`{}`, false},
		{`{"total":null}`, false},
		{`{"total":-1}`, false},
		{`{"total":2.5}`, false},
		{`{"total":"2"}`, false},
		{`{"total":10,"vulnerabilities":[]}`, false},
		{`{"total":0`, false},
	} {
		t.Run(tc.body, func(t *testing.T) {
			client := securityClient(t, func(w http.ResponseWriter, r *http.Request) {
				if got := r.URL.RawQuery; got != "countOnly=true" {
					t.Fatalf("unfiltered count query = %q", got)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tc.body)
			})
			result, err := client.CountSecurityVulnerabilities(t.Context(), SecurityReportFilters{})
			if (err == nil) != tc.valid || result.Total != 0 {
				t.Errorf("count = %+v, error = %v", result, err)
			}
		})
	}
}

// TestGetSecurityReportFilterOptions preserves query IDs, display names, backend order and raw JSON.
func TestGetSecurityReportFilterOptions(t *testing.T) {
	const body = `{
	  "filters":{
	    "computeZoneIds":[{"id":"zone-a","name":"Zone A"}],
	    "nodeGroupIds":[],
	    "gpuTypes":["H200","H100"],
	    "severities":["CRITICAL","HIGH","MEDIUM","LOW"],
	    "componentTypes":[{"id":"gpuDriver","name":"GPU Driver"},{"id":"vbios","name":"VBIOS"}],
	    "futureDimension":["future"]
	  },
	  "sorting":{"fields":["severity","component"],"orders":["asc","desc"],"defaults":{"field":"severity","order":"desc"}},
	  "extra":true
	}`
	client := securityClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != securityPath+"/options" || r.URL.RawQuery != "" || r.Header.Get("Accept") != "application/json" {
			t.Fatalf("unexpected options request %s %s", r.Method, r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	})
	result, err := client.GetSecurityReportFilterOptions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := SecurityReportFilterOptions{
		Filters: SecurityFilterValues{
			ComputeZoneIDs: []IDNameOption{{ID: "zone-a", Name: "Zone A"}},
			NodeGroupIDs:   []IDNameOption{},
			GPUTypes:       []string{"H200", "H100"},
			Severities:     []SecuritySeverity{SecuritySeverityCritical, SecuritySeverityHigh, SecuritySeverityMedium, SecuritySeverityLow},
			ComponentTypes: []IDNameOption{{ID: "gpuDriver", Name: "GPU Driver"}, {ID: "vbios", Name: "VBIOS"}},
		},
		Sorting: SortingOptions{
			Fields:   []string{"severity", "component"},
			Orders:   []string{"asc", "desc"},
			Defaults: SortingDefaults{Field: "severity", Order: "desc"},
		},
		RawJSON: []byte(body),
	}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("options = %+v, want %+v", result, want)
	}
}

// TestSecurityDiscoveryErrors exercises authentication errors, broken envelopes and cancellation.
func TestSecurityDiscoveryErrors(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
	}{
		{"forbidden", http.StatusForbidden, `{"error":"access denied"}`},
		{"options limit", http.StatusUnprocessableEntity, `{"error":"too many options"}`},
		{"missing sorting", http.StatusOK, `{"filters":{}}`},
		{"missing filters", http.StatusOK, `{"sorting":{}}`},
		{"invalid options", http.StatusOK, `{"filters":false,"sorting":{}}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := securityClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			_, err := client.GetSecurityReportFilterOptions(t.Context())
			if err == nil {
				t.Fatal("expected options error")
			}
			if tc.status == http.StatusOK {
				return
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != tc.status {
				t.Fatalf("options error = %v", err)
			}
			_, err = client.CountSecurityVulnerabilities(t.Context(), SecurityReportFilters{})
			if !errors.As(err, &apiErr) || apiErr.StatusCode != tc.status {
				t.Fatalf("count error = %v", err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	client := securityClient(t, func(http.ResponseWriter, *http.Request) { t.Fatal("canceled request reached the handler") })
	if _, err := client.GetSecurityReportFilterOptions(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("options error = %v", err)
	}
	if _, err := client.CountSecurityVulnerabilities(ctx, SecurityReportFilters{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("count error = %v", err)
	}
}
