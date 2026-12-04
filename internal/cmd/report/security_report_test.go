// SPDX-FileCopyrightText: Copyright (c) 2026, NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests the security report command paths, report scopes, and native exports.
package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/NVIDIA/fleet-intelligence-client/internal/cmdtest"
)

const (
	securityReportPath = "/v1/reports/security/vulnerabilities"
	testCVE            = "CVE-2025-23301"
	securityPage       = `{
		"vulnerabilities": [
			{"vulnerability":"CVE-2025-23301","severity":"CRITICAL","component":"gpuDriver","affectedNodes":8,"fixVersions":["Driver 2.0"],"description":null}
		],
		"page":0,"pageSize":1,"total":12,"hasMore":true,
		"summary":{"affectedNodes":34,"totalNodes":72,"distinctComponentCount":2,"severityCounts":{"critical":1,"high":3,"medium":6,"low":2}},
		"futureField":"preserved"
	}`
	machineHeader = "Vulnerability,Affected Component,Current Version,Fix Version,GPU Type,Host Name,Machine ID,Machine Name,BMC MAC Address\r\n"
)

// serveSecurityReport directs the CLI's configured profile to a test server.
func serveSecurityReport(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	cmdtest.SaveConfig(t, server.URL, "test-key")
}

// runSecurityReport executes the same argument sequence used from the terminal.
func runSecurityReport(args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := newRootCmd()
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs(append([]string{"report", "security"}, args...))
	err := cmd.Execute()
	return stdout.String(), err
}

// securityReportFilterArgs exercises the six filters shared by all three commands.
func securityReportFilterArgs() []string {
	return []string{
		"--compute-zone-ids", "11111111-1111-4111-8111-111111111111,22222222-2222-4222-8222-222222222222",
		"--nodegroup-ids", "33333333-3333-4333-8333-333333333333",
		"--gpu-type", "H100,A100",
		"--severities", "CRITICAL,HIGH,MEDIUM,LOW",
		"--component-types", "gpuDriver,vbios",
		"--vulnerability-search", "2025",
	}
}

// checkSecurityReportFilters verifies wire names and repeated-key encoding.
func checkSecurityReportFilters(t *testing.T, q url.Values) {
	t.Helper()
	want := url.Values{
		"computeZoneIds":      {"11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"},
		"nodeGroupIds":        {"33333333-3333-4333-8333-333333333333"},
		"gpuTypes":            {"H100", "A100"},
		"severities":          {"CRITICAL", "HIGH", "MEDIUM", "LOW"},
		"componentTypes":      {"gpuDriver", "vbios"},
		"vulnerabilitySearch": {"2025"},
	}
	for key, expected := range want {
		if !slices.Equal(q[key], expected) {
			t.Errorf("%s = %q, want %q", key, q[key], expected)
		}
	}
	if q.Has("dataSource") || q.Has("window") {
		t.Errorf("unexpected source or time constraint: %s", q.Encode())
	}
}

// TestSecurityReportSummary verifies totals come from the full filtered response.
func TestSecurityReportSummary(t *testing.T) {
	serveSecurityReport(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != securityReportPath {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		q := r.URL.Query()
		checkSecurityReportFilters(t, q)
		if q.Get("pageSize") != "1" || q.Get("countOnly") == "true" {
			t.Errorf("expected summary from a single-row page: %s", q.Encode())
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, securityPage)
	})

	args := securityReportFilterArgs()
	out, err := runSecurityReport(args...)
	if err != nil {
		t.Fatal(err)
	}
	table := strings.Join(strings.Fields(out), " ")
	for _, row := range []string{"TOTAL CVES 12", "AFFECTED MACHINES 34", "TOTAL MACHINES 72", "AFFECTED COMPONENTS 2", "CRITICAL 1", "HIGH 3", "MEDIUM 6", "LOW 2"} {
		if !strings.Contains(table, row) {
			t.Errorf("missing summary row %q in %q", row, out)
		}
	}
	if strings.Contains(out, testCVE) {
		t.Errorf("summary unexpectedly contains an individual CVE: %s", out)
	}

	out, err = runSecurityReport(append(args, "-o", "json")...)
	if err != nil {
		t.Fatal(err)
	}
	var view struct {
		Total       int    `json:"total"`
		Page        int    `json:"page"`
		FutureField string `json:"futureField"`
	}
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		t.Fatal(err)
	}
	if view.Total != 12 || view.Page != 1 || view.FutureField != "preserved" {
		t.Errorf("unexpected summary JSON: %s", out)
	}
}

// TestSecurityReportCVEHelp checks discoverability of the two CVE subcommands.
func TestSecurityReportCVEHelp(t *testing.T) {
	out, err := runSecurityReport("cve")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"list", "export-machines"} {
		if !strings.Contains(out, "\n  "+name+" ") {
			t.Errorf("cve help missing subcommand %q: %s", name, out)
		}
	}
	out, err = runSecurityReport("cve", "export-machines", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "export-machines <CVE-ID>") || !strings.Contains(out, "--format") {
		t.Errorf("export help missing expected usage or CSV format: %s", out)
	}
	for _, flag := range []string{"--all", "--count-only", "--sort-by", "--order", "--page", "--output"} {
		if strings.Contains(out, flag) {
			t.Errorf("export help advertises list-only flag %s: %s", flag, out)
		}
	}
}

// TestSecurityReportCVETable checks the default list layout for a single CVE.
func TestSecurityReportCVETable(t *testing.T) {
	serveSecurityReport(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != securityReportPath {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, securityPage)
	})
	out, err := runSecurityReport("cve", "list")
	if err != nil {
		t.Fatal(err)
	}
	table := strings.Join(strings.Fields(out), " ")
	for _, want := range []string{"CVE SEVERITY COMPONENT AFFECTED MACHINES FIX VERSIONS", testCVE + " CRITICAL GPU Driver 8 Driver 2.0", "Page: 1"} {
		if !strings.Contains(table, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
}

// TestSecurityReportCVEPages checks page numbering, raw fields, and all-page merging.
func TestSecurityReportCVEPages(t *testing.T) {
	for _, all := range []bool{false, true} {
		t.Run(fmt.Sprintf("all=%v", all), func(t *testing.T) {
			var pages []int
			serveSecurityReport(t, func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				checkSecurityReportFilters(t, q)
				if q.Has("countOnly") {
					t.Errorf("unexpected count-only parameter in page request: %s", r.URL)
				}
				page, err := strconv.Atoi(q.Get("page"))
				if err != nil || q.Get("pageSize") != "1" || q.Get("sortBy") != "affectedNodes" || q.Get("order") != "desc" {
					t.Errorf("unexpected page or sort: %s", r.URL)
				}
				pages = append(pages, page)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"page":%d,"pageSize":1,"total":2,"hasMore":%t,"summary":{"affectedNodes":5},"vulnerabilities":[{"vulnerability":"CVE-2025-%d","severity":"HIGH","component":"vbios","futureItem":true}],"futureField":"preserved"}`, page, page == 0, 23301+page)
			})
			args := append([]string{"cve", "list", "--sort-by", "affectedNodes", "--order", "desc", "--page-size", "1", "-o", "json"}, securityReportFilterArgs()...)
			expectedPages := []int{1}
			if all {
				args = append(args, "--all")
				expectedPages = []int{0, 1}
			} else {
				args = append(args, "--count-only=false", "--page", "2")
			}
			out, err := runSecurityReport(args...)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(pages, expectedPages) {
				t.Fatalf("requested pages %v, want %v", pages, expectedPages)
			}

			var response struct {
				Page            int                                     `json:"page"`
				FutureField     string                                  `json:"futureField"`
				Summary         struct{ AffectedNodes int }             `json:"summary"`
				Vulnerabilities []json.RawMessage                       `json:"vulnerabilities"`
				Items           []json.RawMessage                       `json:"items"`
				Pagination      struct{ Page, PagesFetched, Total int } `json:"pagination"`
			}
			if err := json.Unmarshal([]byte(out), &response); err != nil {
				t.Fatal(err)
			}
			items := response.Vulnerabilities
			if all {
				items = response.Items
				if response.Pagination.Page != 1 || response.Pagination.PagesFetched != 2 || response.Pagination.Total != 2 {
					t.Errorf("unexpected all-page metadata: %s", out)
				}
			} else if response.Page != 2 || response.Summary.AffectedNodes != 5 || response.FutureField != "preserved" {
				t.Errorf("unexpected single-page response: %s", out)
			}
			if len(items) != len(expectedPages) {
				t.Fatalf("got %d CVEs, want %d: %s", len(items), len(expectedPages), out)
			}
			for i, raw := range items {
				var item struct {
					Vulnerability string
					FutureItem    bool
				}
				if err := json.Unmarshal(raw, &item); err != nil {
					t.Fatal(err)
				}
				if !item.FutureItem || item.Vulnerability != fmt.Sprintf("CVE-2025-%d", 23301+expectedPages[i]) {
					t.Errorf("unexpected CVE: %s", raw)
				}
			}
		})
	}
}

// TestSecurityReportCSV compares the complete CSV byte stream from each export.
func TestSecurityReportCSV(t *testing.T) {
	for _, tc := range []struct {
		name, path, csv string
		args            []string
	}{
		{"list", securityReportPath, "Vulnerability,Severity,Affected Component,Affected Machines,Fix Version,Description\nCVE-2025-23301,HIGH,VBIOS,2,\"v1\nv2\",\"contains, comma\"\n",
			[]string{"cve", "list", "--format", "csv", "--sort-by", "affectedNodes", "--order", "desc"}},
		{"machines", securityReportPath + "/" + testCVE + "/nodes", machineHeader + "CVE-2025-23301,GPU Driver,\"v1\nv2\",v3,H100,\"host,one\",machine-id,gpu-01,\r\n",
			[]string{"cve", "export-machines", testCVE}},
		{"header only", securityReportPath + "/" + testCVE + "/nodes", machineHeader,
			[]string{"cve", "export-machines", testCVE, "--format", "csv"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			serveSecurityReport(t, func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				checkSecurityReportFilters(t, q)
				if r.Method != http.MethodGet || r.URL.Path != tc.path || r.Header.Get("Accept") != "text/csv" {
					t.Errorf("unexpected CSV request: %s %s, Accept %q", r.Method, r.URL, r.Header.Get("Accept"))
				}
				if q.Has("page") || q.Has("pageSize") || q.Has("countOnly") {
					t.Errorf("unexpected paging or count parameters on CSV: %s", r.URL)
				}
				if tc.path == securityReportPath && (q.Get("format") != "csv" || q.Get("sortBy") != "affectedNodes" || q.Get("order") != "desc") {
					t.Errorf("unexpected list CSV sort or format: %s", r.URL)
				}
				if tc.path != securityReportPath && (q.Has("sortBy") || q.Has("order")) {
					t.Errorf("unexpected sort on machine export: %s", r.URL)
				}
				w.Header().Set("Content-Type", "text/csv")
				fmt.Fprint(w, tc.csv)
			})
			out, err := runSecurityReport(append(tc.args, securityReportFilterArgs()...)...)
			if err != nil || out != tc.csv {
				t.Fatalf("CSV: err=%v\ngot  %q\nwant %q", err, out, tc.csv)
			}
		})
	}
}

// TestSecurityReportInvalidArguments ensures usage errors cannot start a request or write a CSV.
func TestSecurityReportInvalidArguments(t *testing.T) {
	serveSecurityReport(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s", r.URL)
		w.WriteHeader(http.StatusBadRequest)
	})
	for _, args := range [][]string{
		{"cves"}, {"cves", testCVE, "machines"}, {"cve", "list", testCVE},
		{"cve", "export-machines"}, {"cve", testCVE, "machines"},
		{"cve", "export-machines", "CVE-2025-1"}, {"cve", "export-machines", testCVE, "extra"},
		{"cve", "export-machines", testCVE, "-o", "json"}, {"cve", "export-machines", testCVE, "--format", "json"},
		{"cve", "export-machines", testCVE, "--page", "1"}, {"cve", "export-machines", testCVE, "--all"},
		{"cve", "export-machines", testCVE, "--sort-by", "component"}, {"cve", "export-machines", testCVE, "--order", "asc"},
		{"cve", "list", "--format", "csv", "--page-size", "1"}, {"cve", "list", "--format", "csv", "-o", "table"},
		{"cve", "list", "--sort-by", "description"}, {"cve", "list", "--order", "backward"}, {"--severities", "FATAL"},
		{"cve", "list", "--component-types", "cuda"}, {"--window", "1h"}, {"--data-source", "oob"},
		{"cve", "list", "--count-only", "--format", "csv"}, {"cve", "list", "--count-only", "--page", "1"},
		{"cve", "list", "--count-only", "--page-size", "1"}, {"cve", "list", "--count-only", "--all"},
		{"cve", "list", "--count-only", "--sort-by", "severity"}, {"cve", "list", "--count-only", "--order", "desc"},
		{"cve", "export-machines", testCVE, "--count-only"}, {"cve", "export-machines", testCVE, "--count-only=false"},
		{"cve", "export-machines", testCVE, "--page-size", "1"},
		{"options", "--severities", "HIGH"}, {"--gpu-type", "H100", "options"}, {"options", "--page", "1"},
		{"options", "--sort-by", "component"}, {"options", "--order", "asc"}, {"options", "--all"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			out, err := runSecurityReport(args...)
			if err == nil || out != "" {
				t.Fatalf("got error %v and stdout %q", err, out)
			}
		})
	}
}

// TestSecurityReportCSVError verifies an API error cannot masquerade as an empty export.
func TestSecurityReportCSVError(t *testing.T) {
	serveSecurityReport(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"Not Found"}`)
	})
	out, err := runSecurityReport("cve", "export-machines", testCVE)
	if err == nil || out != "" {
		t.Fatalf("expected an error and empty CSV output, got %v and %q", err, out)
	}
}

// TestSecurityReportCVECountOnly checks the lightweight request and both output formats.
func TestSecurityReportCVECountOnly(t *testing.T) {
	for _, tc := range []struct {
		name  string
		total int64
		json  bool
	}{
		{"text", 42, false}, {"json", 42, true}, {"zero text", 0, false}, {"zero json", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			body := fmt.Sprintf(`{"total":%d}`, tc.total)
			serveSecurityReport(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				q := r.URL.Query()
				checkSecurityReportFilters(t, q)
				// Only the six filter keys and the count selector belong on this request.
				if r.Method != http.MethodGet || r.URL.Path != securityReportPath || !slices.Equal(q["countOnly"], []string{"true"}) || len(q) != 7 {
					t.Errorf("unexpected count request: %s %s", r.Method, r.URL)
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, body)
			})
			args := append(securityReportFilterArgs(), "cve", "list", "--count-only")
			want := fmt.Sprintf("Total Entries: %d\n", tc.total)
			if tc.json {
				args = append(args, "--output", "json")
				want = body + "\n"
			}
			out, err := runSecurityReport(args...)
			if err != nil || calls != 1 || out != want {
				t.Fatalf("count: calls=%d, err=%v, stdout=%q; want one request and %q", calls, err, out, want)
			}
		})
	}
}

// TestSecurityReportOptions verifies display names, selectable IDs, and server-provided sorting.
func TestSecurityReportOptions(t *testing.T) {
	const body = `{
		"filters": {
			"computeZoneIds":[{"id":"west-zone-id","name":"West Zone"}],
			"nodeGroupIds":[{"id":"training-group-id","name":"Training Group"}],
			"gpuTypes":["H100","H200"],
			"severities":["CRITICAL","HIGH"],
			"componentTypes":[{"id":"gpuDriver","name":"GPU Driver"},{"id":"vbios","name":"GPU Firmware"}],
			"futureChoices":[]
		},
		"sorting": {
			"fields":["vulnerability","severity","affectedNodes","component"],
			"orders":["asc","desc"],
			"defaults":{"field":"affectedNodes","order":"asc"}
		},
		"futureField":{"nested":["keep",2]}
	}`
	serveSecurityReport(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != securityReportPath+"/options" || r.URL.RawQuery != "" {
			t.Errorf("unexpected options request: %s %s", r.Method, r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	})
	out, err := runSecurityReport("options")
	if err != nil {
		t.Fatal(err)
	}
	for _, consumer := range []string{"report security cve list", "report security cve export-machines", "Sorting for 'report security cve list'"} {
		if !strings.Contains(out, consumer) {
			t.Errorf("security options missing command %q: %s", consumer, out)
		}
	}
	if strings.Contains(out, "report security cves") {
		t.Errorf("security options still advertises the obsolete command: %s", out)
	}
	for heading, values := range map[string][]string{
		"--compute-zone-ids": {"west-zone-id", "West Zone"},
		"--nodegroup-ids":    {"training-group-id", "Training Group"},
		"--gpu-type":         {"H100", "H200"},
		"--severities":       {"CRITICAL", "HIGH"},
		"--component-types":  {"gpuDriver", "GPU Driver", "vbios", "GPU Firmware"},
		"--sort-by":          {"vulnerability", "severity", "affectedNodes", "component", "(default: affectedNodes)"},
		"--order":            {"asc", "desc", "(default: asc)"},
	} {
		section := cmdtest.SectionBody(t, out, heading)
		for _, value := range values {
			if !strings.Contains(section, value) {
				t.Errorf("security options %s missing %q: %s", heading, value, section)
			}
		}
	}
	out, err = runSecurityReport("options", "--output", "json")
	if err != nil || strings.TrimSpace(out) != body {
		t.Fatalf("raw options JSON: err=%v, stdout=%s", err, out)
	}
}

// TestSecurityReportDiscoveryErrors verifies API errors never print counts or options.
func TestSecurityReportDiscoveryErrors(t *testing.T) {
	serveSecurityReport(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		fmt.Fprint(w, `{"error":"Report unavailable"}`)
	})
	for _, args := range [][]string{{"cve", "list", "--count-only"}, {"options", "-o", "json"}} {
		if out, err := runSecurityReport(args...); err == nil || out != "" {
			t.Errorf("%v: err=%v, stdout=%q", args, err, out)
		}
	}
}
