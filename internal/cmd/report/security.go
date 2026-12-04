// SPDX-FileCopyrightText: Copyright (c) 2026, NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// This file defines fleet security reports, CVE counts, exports, and filter discovery.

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

// securityFilters holds the filter flags shared by the summary, CVE list, count, and exports.
type securityFilters struct {
	computeZoneIDs, nodeGroupIDs, gpuTypes []string
	severities, componentTypes             []string
	search                                 string
}

// securityListFlags selects the sort order and export format for the CVE list.
type securityListFlags struct {
	sortBy, order, format string
	countOnly             bool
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
and one accompanying CVE row when available. Use 'cve list' to browse all findings
and options to see the supported filter values.`,
		Example: `  nvfleetint report security
  nvfleetint report security --severities CRITICAL,HIGH`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSecuritySummary(cmd, filters, cmdutil.ResolveCommon(cmd, common))
		},
	}
	registerSecurityFilters(cmd, &filters)
	cmdutil.RegisterReadFlags(cmd, common)
	cmd.AddCommand(newSecurityCVECmd(), newSecurityOptionsCmd())
	return cmd
}

// registerSecurityFilters attaches fleet finding filters only to commands that consume them.
func registerSecurityFilters(cmd *cobra.Command, filters *securityFilters) {
	flags := cmd.Flags()
	flags.StringArrayVar(&filters.computeZoneIDs, "compute-zone-ids", nil, "Comma-separated compute zone IDs to filter")
	flags.StringArrayVar(&filters.nodeGroupIDs, "nodegroup-ids", nil, "Comma-separated node group IDs to filter")
	flags.StringArrayVar(&filters.gpuTypes, "gpu-type", nil, "Comma-separated GPU types to filter")
	flags.StringArrayVar(&filters.severities, "severities", nil, "Comma-separated CVE severity ratings: CRITICAL, HIGH, MEDIUM, LOW")
	flags.StringArrayVar(&filters.componentTypes, "component-types", nil, "Comma-separated component types: gpuDriver, vbios")
	flags.StringVar(&filters.search, "vulnerability-search", "", "Case-insensitive substring of a CVE ID")
}

// newSecurityCVECmd groups the CVE list and per-CVE machine export.
func newSecurityCVECmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cve",
		Short: "List fleet CVEs and export affected machines",
	}
	cmd.AddCommand(newSecurityCVEListCmd(), newSecurityCVEExportMachinesCmd())
	cmdutil.RejectUnknownSubcommands(cmd)
	return cmd
}

// newSecurityCVEListCmd creates the filtered CVE list, count, and CSV report.
func newSecurityCVEListCmd() *cobra.Command {
	var filters securityFilters
	var flags securityListFlags
	common := cmdutil.NewCommon()
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List or count matching fleet CVEs",
		Long: `List one row per distinct CVE. Use --format csv to export all filtered rows.
Use --count-only for the exact number of distinct matching CVEs. Run
'nvfleetint report security options' to see the available filters and sorting.`,
		Example: `  nvfleetint report security cve list --severities CRITICAL,HIGH
  nvfleetint report security cve list --count-only --severities CRITICAL
  nvfleetint report security cve list --sort-by affectedNodes --order desc
  nvfleetint report security cve list --format csv > vulnerabilities.csv`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSecurityCVEs(cmd, filters, flags, cmdutil.ResolveCommon(cmd, common))
		},
	}
	registerSecurityFilters(cmd, &filters)
	cmd.Flags().BoolVar(&flags.countOnly, "count-only", false, "Return the exact number of matching CVEs; incompatible with sorting, pagination, and CSV")
	cmd.Flags().StringVar(&flags.sortBy, "sort-by", "", "Sort CVEs by vulnerability, severity, component, or affectedNodes")
	cmd.Flags().StringVar(&flags.order, "order", "", "Sort order: asc or desc")
	cmd.Flags().StringVar(&flags.format, "format", string(nvfleetint.ReportFormatJSON), "Report format: json or csv")
	cmdutil.RegisterListFlags(cmd, common)
	return cmd
}

// newSecurityCVEExportMachinesCmd creates the CSV export for a single CVE.
func newSecurityCVEExportMachinesCmd() *cobra.Command {
	var filters securityFilters
	var format string
	common := cmdutil.NewCommon()
	cmd := &cobra.Command{
		Use:     "export-machines <CVE-ID>",
		Short:   "Write machines affected by one CVE to stdout as CSV",
		Long:    "Write one CSV row per affected machine in API order. Use the security filters to narrow the export.",
		Example: "  nvfleetint report security cve export-machines CVE-2025-23301 > affected-machines.csv",
		Args:    cmdutil.RequireSingleArg("CVE ID"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSecurityMachines(cmd, args[0], filters, format, cmdutil.ResolveCommon(cmd, common))
		},
	}
	registerSecurityFilters(cmd, &filters)
	cmd.Flags().StringVar(&format, "format", string(nvfleetint.ReportFormatCSV), "Export format: csv")
	cmdutil.RegisterTimeoutFlag(cmd, common)
	cmdutil.RegisterProfileFlag(cmd, common)
	return cmd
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
func runSecurityMachines(cmd *cobra.Command, cve string, shared securityFilters, format string, common cmdutil.Resolved) error {
	if err := nvfleetint.ValidateSecurityVulnerabilityID(cve); err != nil {
		return cmdutil.RenderOptionError(err, securityFlagNames)
	}
	if err := cmdutil.ValidateReadFlags(common); err != nil {
		return err
	}
	if format != string(nvfleetint.ReportFormatCSV) {
		return errors.New("export-machines supports only --format csv")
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
	if err := cmdutil.ValidateCountOnlyFlags(cmd, flags.countOnly); err != nil {
		return err
	}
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
		if flags.countOnly {
			return errors.New("--count-only cannot be used with --format csv")
		}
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
	if flags.countOnly {
		count, err := client.CountSecurityVulnerabilities(cmd.Context(), filters)
		if err != nil {
			return err
		}
		if common.Output == clioutput.FormatJSON {
			return clioutput.WriteRawJSON(w, count.RawJSON)
		}
		_, err = fmt.Fprintf(w, "Total Entries: %d\n", count.Total)
		return err
	}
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

// newSecurityOptionsCmd lists filter and sort choices for the caller's full authorized fleet.
func newSecurityOptionsCmd() *cobra.Command {
	common := cmdutil.NewCommon()
	cmd := &cobra.Command{
		Use:   "options",
		Short: "Show security report filter values and CVE list sort fields",
		Long: `Show the compute zones, node groups, GPU types, severities, and components
available to the security reports, plus the CVE list sort fields and order.
Options apply to the full authorized fleet. CVE ID search accepts free text.`,
		Example: `  nvfleetint report security options
  nvfleetint report security options -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved := cmdutil.ResolveCommon(cmd, common)
			if err := cmdutil.ValidateReadFlags(resolved); err != nil {
				return err
			}
			client, err := cmdutil.New(resolved)
			if err != nil {
				return err
			}
			options, err := client.GetSecurityReportFilterOptions(cmd.Context())
			if err != nil {
				return err
			}
			if resolved.Output == clioutput.FormatJSON {
				return clioutput.WriteRawJSON(cmd.OutOrStdout(), options.RawJSON)
			}
			return writeSecurityOptionsTable(cmd.OutOrStdout(), options)
		},
	}
	cmdutil.RegisterReadFlags(cmd, common)
	return cmd
}

// writeSecurityOptionsTable maps the keyed security response to the shared CLI options layout.
func writeSecurityOptionsTable(w io.Writer, options nvfleetint.SecurityReportFilterOptions) error {
	filters := options.Filters
	fields := []nvfleetint.FilterField{
		{Name: "computeZoneIds", Options: securityNamedOptions(filters.ComputeZoneIDs)},
		{Name: "nodeGroupIds", Options: securityNamedOptions(filters.NodeGroupIDs)},
		{Name: "gpuTypes", Options: securityValueOptions(filters.GPUTypes)},
		{Name: "severities", Options: securityValueOptions(filters.Severities)},
		{Name: "componentTypes", Options: securityNamedOptions(filters.ComponentTypes)},
	}
	renderer := cmdutil.OptionsRenderer{
		Consumers:     []string{"report security", "report security cve list", "report security cve export-machines <CVE-ID>"},
		SortConsumers: []string{"report security cve list"},
		Filters:       make(map[string]cmdutil.OptionFlag, len(fields)),
		SortAccepted: func(field string) bool {
			return nvfleetint.SecurityReportSortBy(field).Valid()
		},
	}
	for _, field := range fields {
		renderer.Filters[field.Name] = cmdutil.OptionFlag{Name: securityFlagNames[field.Name].Flag}
	}
	return renderer.Write(w, nvfleetint.FilterOptions{Filters: nvfleetint.Filters{Fields: fields}, Sorting: options.Sorting})
}

// securityNamedOptions keeps each accepted filter ID next to its display name.
func securityNamedOptions(values []nvfleetint.IDNameOption) []nvfleetint.FilterOption {
	options := make([]nvfleetint.FilterOption, len(values))
	for i, value := range values {
		options[i] = nvfleetint.FilterOption{ID: value.ID, Value: value.Name}
	}
	return options
}

// securityValueOptions lists a GPU type or severity by the value that the filter accepts.
func securityValueOptions[T ~string](values []T) []nvfleetint.FilterOption {
	options := make([]nvfleetint.FilterOption, len(values))
	for i, value := range values {
		options[i] = nvfleetint.FilterOption{Value: string(value)}
	}
	return options
}
