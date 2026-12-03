// SPDX-FileCopyrightText: Copyright (c) 2026, NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// This file defines the fleet security summary, CVE list, and affected-machine export.

package report

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/NVIDIA/fleet-intelligence-client/internal/cmdutil"
	clioutput "github.com/NVIDIA/fleet-intelligence-client/internal/output"
	"github.com/NVIDIA/fleet-intelligence-client/nvfleetint"
	"github.com/spf13/cobra"
)

// securityFilters holds the filter flags shared by all security report requests.
type securityFilters struct {
	computeZoneIDs, nodeGroupIDs, gpuTypes []string
	severities, componentTypes             []string
	search                                 string
}

// securityListFlags selects the sort order and export format for the CVE list.
type securityListFlags struct {
	sortBy, order, format string
}

var securityFlagNames = map[string]cmdutil.OptionFlagName{
	"computeZoneIds":      {Flag: "--compute-zone-ids"},
	"nodeGroupIds":        {Flag: "--nodegroup-ids"},
	"gpuTypes":            {Flag: "--gpu-type"},
	"severities":          {Flag: "--severities"},
	"componentTypes":      {Flag: "--component-types"},
	"vulnerabilitySearch": {Flag: "--vulnerability-search"},
	"vulnerability":       {Flag: "CVE ID"},
	"page":                {Flag: "--page"},
	"pageSize":            {Flag: "--page-size"},
	"sortBy":              {Flag: "--sort-by"},
	"order":               {Flag: "--order"},
	"format":              {Flag: "--format"},
}

// newReportSecurityCmd creates the fleet summary command and registers its CVE drill-down.
func newReportSecurityCmd() *cobra.Command {
	var filters securityFilters
	common := cmdutil.NewCommon()
	cmd := &cobra.Command{
		Use:   "security",
		Short: "Summarize current fleet security vulnerabilities",
		Long: `Show the full filtered fleet summary across in-band and out-of-band findings.
A machine affected by several CVEs counts once. JSON includes the API summary
and one accompanying CVE row when available. Use cves to browse all findings.`,
		Example: `  nvfleetint report security
  nvfleetint report security --severities CRITICAL,HIGH`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSecuritySummary(cmd, filters, cmdutil.ResolveCommon(cmd, common))
		},
	}
	flags := cmd.PersistentFlags()
	flags.StringArrayVar(&filters.computeZoneIDs, "compute-zone-ids", nil, "Comma-separated compute zone IDs to filter")
	flags.StringArrayVar(&filters.nodeGroupIDs, "nodegroup-ids", nil, "Comma-separated node group IDs to filter")
	flags.StringArrayVar(&filters.gpuTypes, "gpu-type", nil, "Comma-separated GPU types to filter")
	flags.StringArrayVar(&filters.severities, "severities", nil, "Comma-separated CVE severity ratings: CRITICAL, HIGH, MEDIUM, LOW")
	flags.StringArrayVar(&filters.componentTypes, "component-types", nil, "Comma-separated component types: gpuDriver, vbios")
	flags.StringVar(&filters.search, "vulnerability-search", "", "Case-insensitive substring of a CVE ID")
	cmdutil.RegisterReadFlags(cmd, common)
	cmd.AddCommand(newSecurityCVEsCmd(&filters))
	return cmd
}

// newSecurityCVEsCmd creates the paginated list and parses the positional machine export.
func newSecurityCVEsCmd(filters *securityFilters) *cobra.Command {
	var flags securityListFlags
	common := cmdutil.NewCommon()
	cmd := &cobra.Command{
		Use:   "cves [<CVE-ID> machines]",
		Short: "List fleet CVEs or export machines affected by a CVE",
		Long: `List one row per distinct CVE. Use --format csv to export all filtered rows.
Add <CVE-ID> machines to write the affected machines directly to stdout as CSV.
The machine export accepts the security filters and always uses the API's
machine order. Output, pagination and sorting flags apply to the CVE list.`,
		Example: `  nvfleetint report security cves --severities CRITICAL,HIGH
  nvfleetint report security cves --sort-by affectedNodes --order desc
  nvfleetint report security cves --format csv > vulnerabilities.csv
  nvfleetint report security cves CVE-2025-23301 machines > machines.csv`,
		Args: validateSecurityCVEArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			options := cmdutil.ResolveCommon(cmd, common)
			if len(args) != 0 {
				return runSecurityMachines(cmd, args[0], *filters, flags, options)
			}
			return runSecurityCVEs(cmd, *filters, flags, options)
		},
	}
	cmd.Flags().StringVar(&flags.sortBy, "sort-by", "", "Sort CVEs by vulnerability, severity, component, or affectedNodes")
	cmd.Flags().StringVar(&flags.order, "order", "", "Sort order: asc or desc")
	cmd.Flags().StringVar(&flags.format, "format", string(nvfleetint.ReportFormatJSON), "Report format: json or csv (machines always exports CSV)")
	cmdutil.RegisterListFlags(cmd, common)
	return cmd
}

// validateSecurityCVEArgs distinguishes the list from the exact machine-export form.
func validateSecurityCVEArgs(_ *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	if len(args) != 2 || args[1] != "machines" {
		return errors.New("expected cves or cves <CVE-ID> machines")
	}
	return cmdutil.RenderOptionError(nvfleetint.ValidateSecurityVulnerabilityID(args[0]), securityFlagNames)
}

// securityFilterValues splits repeated, comma-separated flags. An empty entry is
// retained so the SDK can reject it with the name of the offending filter.
func securityFilterValues[T ~string](values []string) []T {
	var normalized []T
	for _, value := range values {
		for entry := range strings.SplitSeq(value, ",") {
			normalized = append(normalized, T(strings.TrimSpace(entry)))
		}
	}
	return normalized
}

// options builds and validates the security filters before credential resolution.
func (flags securityFilters) options() (nvfleetint.SecurityReportFilters, error) {
	filters := nvfleetint.SecurityReportFilters{
		ComputeZoneIDs:      securityFilterValues[string](flags.computeZoneIDs),
		NodeGroupIDs:        securityFilterValues[string](flags.nodeGroupIDs),
		GPUTypes:            securityFilterValues[string](flags.gpuTypes),
		Severities:          securityFilterValues[nvfleetint.SecuritySeverity](flags.severities),
		ComponentTypes:      securityFilterValues[nvfleetint.VulnerabilityComponent](flags.componentTypes),
		VulnerabilitySearch: strings.TrimSpace(flags.search),
	}
	return filters, cmdutil.RenderOptionError(filters.Validate(), securityFlagNames)
}

// runSecuritySummary fetches the smallest page because the summary spans the full filtered fleet.
func runSecuritySummary(cmd *cobra.Command, flags securityFilters, common cmdutil.Resolved) error {
	if err := cmdutil.ValidateReadFlags(common); err != nil {
		return err
	}
	filters, err := flags.options()
	if err != nil {
		return err
	}
	client, err := cmdutil.New(common)
	if err != nil {
		return err
	}
	pageSize := 1
	report, err := client.GetSecurityReport(cmd.Context(), nvfleetint.SecurityReportOptions{
		SecurityReportFilters: filters,
		PageSize:              &pageSize,
	})
	if err != nil {
		return err
	}
	if common.Output == clioutput.FormatJSON {
		return cmdutil.WritePaginatedListJSON(cmd.OutOrStdout(), report.RawJSON, nil)
	}
	summary := report.Summary
	return clioutput.WriteTable(cmd.OutOrStdout(), []string{"FIELD", "VALUE"}, [][]string{
		{"TOTAL CVES", strconv.Itoa(report.Total)},
		{"AFFECTED MACHINES", strconv.Itoa(summary.AffectedNodes)},
		{"TOTAL MACHINES", strconv.Itoa(summary.TotalNodes)},
		{"AFFECTED COMPONENTS", strconv.Itoa(summary.DistinctComponentCount)},
		{"CRITICAL", strconv.Itoa(summary.SeverityCounts.Critical)},
		{"HIGH", strconv.Itoa(summary.SeverityCounts.High)},
		{"MEDIUM", strconv.Itoa(summary.SeverityCounts.Medium)},
		{"LOW", strconv.Itoa(summary.SeverityCounts.Low)},
	})
}

// runSecurityMachines writes the backend's CSV bytes directly to the command output.
func runSecurityMachines(cmd *cobra.Command, cve string, shared securityFilters, flags securityListFlags, common cmdutil.Resolved) error {
	if err := cmdutil.ValidateReadFlags(common); err != nil {
		return err
	}
	if cmd.Flags().Changed("format") && flags.format != string(nvfleetint.ReportFormatCSV) {
		return errors.New("affected machines supports only --format csv")
	}
	for _, name := range []string{"output", "all", "page", "page-size", "sort-by", "order"} {
		if cmd.Flags().Changed(name) {
			return fmt.Errorf("--%s cannot be used with an affected-machine CSV export", name)
		}
	}
	filters, err := shared.options()
	if err != nil {
		return err
	}
	client, err := cmdutil.New(common)
	if err != nil {
		return err
	}
	data, err := client.GetSecurityAffectedMachinesCSV(cmd.Context(), cve, filters)
	if err != nil {
		return err
	}
	return writeRawReportBytes(cmd.OutOrStdout(), data)
}

// runSecurityCVEs selects the native CSV export or renders one or all JSON pages.
func runSecurityCVEs(cmd *cobra.Command, shared securityFilters, flags securityListFlags, common cmdutil.Resolved) error {
	if err := cmdutil.ValidateListFlags(common); err != nil {
		return err
	}
	filters, err := shared.options()
	if err != nil {
		return err
	}
	opts := nvfleetint.SecurityReportOptions{
		SecurityReportFilters: filters,
		Format:                nvfleetint.ReportFormat(flags.format),
		SortBy:                nvfleetint.SecurityReportSortBy(flags.sortBy),
		Order:                 nvfleetint.SecurityReportSortOrder(flags.order),
	}
	if opts.Format == nvfleetint.ReportFormatCSV {
		if common.OutputSet {
			return errors.New("--output cannot be used with --format csv")
		}
		if common.AllSet || common.PageSet || common.PageSizeSet {
			return errors.New("pagination flags cannot be used with --format csv")
		}
	}
	cmdutil.ApplyPagination(common, func(page *int) { opts.Page = page }, func(size *int) { opts.PageSize = size })
	if err := opts.Validate(); err != nil {
		return cmdutil.RenderOptionError(err, securityFlagNames)
	}
	client, err := cmdutil.New(common)
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	if common.All {
		var rows []nvfleetint.SecurityVulnerability
		merged, err := cmdutil.FetchAllPages("vulnerabilities", func(page int) (nvfleetint.SecurityReport, error) {
			opts.Page = &page
			return client.GetSecurityReport(cmd.Context(), opts)
		}, func(report nvfleetint.SecurityReport) {
			if common.Output != clioutput.FormatJSON {
				rows = append(rows, report.Vulnerabilities...)
			}
		})
		if err != nil {
			return err
		}
		if common.Output == clioutput.FormatJSON {
			return cmdutil.WritePaginatedListJSON(w, nil, merged)
		}
		return writeSecurityCVETable(w, rows)
	}
	report, err := client.GetSecurityReport(cmd.Context(), opts)
	if err != nil {
		return err
	}
	if opts.Format == nvfleetint.ReportFormatCSV {
		return writeRawReportBytes(w, report.RawCSV)
	}
	if common.Output == clioutput.FormatJSON {
		return cmdutil.WritePaginatedListJSON(w, report.RawJSON, nil)
	}
	if err := writeSecurityCVETable(w, report.Vulnerabilities); err != nil {
		return err
	}
	return clioutput.WritePaginationFooter(w, clioutput.Pagination{Page: report.Page, PageSize: report.PageSize, Total: report.Total})
}

// writeSecurityCVETable shows each vulnerability with its affected machines and available fixes.
func writeSecurityCVETable(w io.Writer, vulnerabilities []nvfleetint.SecurityVulnerability) error {
	rows := make([][]string, 0, len(vulnerabilities))
	for _, cve := range vulnerabilities {
		component := string(cve.Component)
		switch cve.Component {
		case nvfleetint.VulnerabilityComponentGPUDriver:
			component = "GPU Driver"
		case nvfleetint.VulnerabilityComponentVBIOS:
			component = "VBIOS"
		}
		rows = append(rows, []string{
			cve.Vulnerability, string(cve.Severity), component, strconv.Itoa(cve.AffectedNodes),
			clioutput.FormatStringList(cve.FixVersions),
		})
	}
	return clioutput.WriteTable(w, []string{"CVE", "SEVERITY", "COMPONENT", "AFFECTED MACHINES", "FIX VERSIONS"}, rows)
}
