// SPDX-FileCopyrightText: Copyright (c) 2026, NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvfleetint

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/NVIDIA/fleet-intelligence-client/internal/generated/fleetapi"
	openapitypes "github.com/oapi-codegen/runtime/types"
)

// SecuritySeverity is the catalog severity of a security vulnerability.
type SecuritySeverity string

// VulnerabilityComponent identifies the component affected by a vulnerability.
type VulnerabilityComponent string

// SecurityReportSortBy selects a field to sort the vulnerability report by.
type SecurityReportSortBy string

// SecurityReportSortOrder selects the direction of a vulnerability report sort.
type SecurityReportSortOrder string

const (
	SecuritySeverityCritical SecuritySeverity = "CRITICAL"
	SecuritySeverityHigh     SecuritySeverity = "HIGH"
	SecuritySeverityMedium   SecuritySeverity = "MEDIUM"
	SecuritySeverityLow      SecuritySeverity = "LOW"

	VulnerabilityComponentGPUDriver VulnerabilityComponent = "gpuDriver"
	VulnerabilityComponentVBIOS     VulnerabilityComponent = "vbios"

	SecurityReportSortByVulnerability SecurityReportSortBy    = "vulnerability"
	SecurityReportSortBySeverity      SecurityReportSortBy    = "severity"
	SecurityReportSortByAffectedNodes SecurityReportSortBy    = "affectedNodes"
	SecurityReportSortByComponent     SecurityReportSortBy    = "component"
	SecurityReportOrderAsc            SecurityReportSortOrder = "asc"
	SecurityReportOrderDesc           SecurityReportSortOrder = "desc"

	securityReportMaxFilterValues    = 100
	securityReportMaxPageSize        = 100
	securityReportDefaultPageSize    = 10
	securityReportMaxSearchLength    = 128
	securityVulnerabilityMaxIDLength = 64
)

var securityVulnerabilityIDPattern = regexp.MustCompile(`^CVE-[0-9]{4}-[0-9]{4,}$`)

// SecurityReportFilters limits current findings across active in-band and OOB sources.
type SecurityReportFilters struct {
	ComputeZoneIDs      []string
	NodeGroupIDs        []string
	GPUTypes            []string
	Severities          []SecuritySeverity
	ComponentTypes      []VulnerabilityComponent
	VulnerabilitySearch string
}

// SecurityReportOptions selects a JSON page or a CSV export of all matching vulnerabilities.
type SecurityReportOptions struct {
	SecurityReportFilters
	Page, PageSize *int
	SortBy         SecurityReportSortBy
	Order          SecurityReportSortOrder
	Format         ReportFormat
}

// VulnerabilitySeverityCounts counts distinct matching vulnerabilities by severity.
type VulnerabilitySeverityCounts struct {
	Critical int `json:"critical"`
	High     int `json:"high"`
	Medium   int `json:"medium"`
	Low      int `json:"low"`
}

// SecurityVulnerabilitySummary describes the full filtered result across pages.
type SecurityVulnerabilitySummary struct {
	AffectedNodes          int                         `json:"affectedNodes"`
	DistinctComponentCount int                         `json:"distinctComponentCount"`
	SeverityCounts         VulnerabilitySeverityCounts `json:"severityCounts"`
	TotalNodes             int                         `json:"totalNodes"`
}

// SecurityVulnerability describes one CVE and its impact on matching machines.
type SecurityVulnerability struct {
	Vulnerability    string                 `json:"vulnerability"`
	VulnerabilityURL string                 `json:"vulnerabilityUrl"`
	Severity         SecuritySeverity       `json:"severity"`
	Component        VulnerabilityComponent `json:"component"`
	AffectedNodes    int                    `json:"affectedNodes"`
	Description      *string                `json:"description"`
	FixVersions      []string               `json:"fixVersions"`
}

// SecurityReport carries one vulnerability page or the original CSV export.
type SecurityReport struct {
	Vulnerabilities []SecurityVulnerability      `json:"vulnerabilities"`
	Summary         SecurityVulnerabilitySummary `json:"summary"`
	Page            int                          `json:"page"`
	PageSize        int                          `json:"pageSize"`
	Total           int                          `json:"total"`
	HasMore         bool                         `json:"hasMore"`
	RawJSON         []byte                       `json:"-"`
	RawCSV          []byte                       `json:"-"`
}

// PageInfo reports the pagination envelope of a JSON vulnerability report.
func (r SecurityReport) PageInfo() PageInfo {
	return PageInfo{
		Page:     r.Page,
		PageSize: r.PageSize,
		Total:    r.Total,
		HasMore:  &r.HasMore,
		RawJSON:  r.RawJSON,
	}
}

// ValidateSecurityVulnerabilityID checks the CVE identifier accepted for an affected-machine export.
func ValidateSecurityVulnerabilityID(id string) error {
	if len(id) > securityVulnerabilityMaxIDLength || !securityVulnerabilityIDPattern.MatchString(id) {
		return invalidOption("vulnerability", "vulnerability ID", id, "a CVE ID such as CVE-2025-23301 (at most 64 characters)")
	}
	return nil
}

// Validate checks the filters shared by vulnerability reports and affected-machine exports.
func (f SecurityReportFilters) Validate() error {
	if err := validateSecurityFilter("computeZoneIds", f.ComputeZoneIDs, validSecurityUUID, "UUIDs"); err != nil {
		return err
	}
	if err := validateSecurityFilter("nodeGroupIds", f.NodeGroupIDs, validSecurityUUID, "UUIDs"); err != nil {
		return err
	}
	if err := validateSecurityFilter("gpuTypes", f.GPUTypes, nil, "a nonempty GPU type"); err != nil {
		return err
	}
	if err := validateSecurityFilter("severities", f.Severities, SecuritySeverity.Valid, "CRITICAL, HIGH, MEDIUM, or LOW"); err != nil {
		return err
	}
	if err := validateSecurityFilter("componentTypes", f.ComponentTypes, VulnerabilityComponent.Valid, "gpuDriver or vbios"); err != nil {
		return err
	}
	if utf8.RuneCountInString(strings.TrimSpace(f.VulnerabilitySearch)) > securityReportMaxSearchLength {
		return invalidOption("vulnerabilitySearch", "vulnerability search", f.VulnerabilitySearch, "at most 128 characters")
	}
	return nil
}

// Valid reports whether the catalog accepts the severity.
func (v SecuritySeverity) Valid() bool {
	return fleetapi.ModelsSecurityVulnerabilitySeverity(v).Valid()
}

// Valid reports whether the vulnerability report supports the component.
func (v VulnerabilityComponent) Valid() bool {
	return fleetapi.ModelsVulnerabilityComponent(v).Valid()
}

// validSecurityUUID accepts the UUID spellings supported by the API.
func validSecurityUUID(s string) bool {
	var id openapitypes.UUID
	return id.UnmarshalText([]byte(s)) == nil
}

// validateSecurityFilter checks a repeated query key before serializing it.
func validateSecurityFilter[T ~string](key string, values []T, valid func(T) bool, expected string) error {
	if len(values) > securityReportMaxFilterValues {
		return invalidOption(key, key, strconv.Itoa(len(values)), "at most 100 values")
	}
	for _, value := range values {
		if strings.TrimSpace(string(value)) == "" || (valid != nil && !valid(value)) {
			return invalidOption(key, key, string(value), expected)
		}
	}
	return nil
}

// Validate checks the requested output, page, filters and sorting.
func (o SecurityReportOptions) Validate() error {
	if err := o.SecurityReportFilters.Validate(); err != nil {
		return err
	}
	format, err := normalizeReportFormat(o.Format)
	if err != nil {
		return err
	}
	if o.SortBy != "" && !fleetapi.GetV1ReportsSecurityVulnerabilitiesParamsSortBy(o.SortBy).Valid() {
		return invalidOption("sortBy", "security report sort field", string(o.SortBy), "vulnerability, severity, affectedNodes, or component")
	}
	if o.Order != "" && !fleetapi.GetV1ReportsSecurityVulnerabilitiesParamsOrder(o.Order).Valid() {
		return invalidOption("order", "security report sort order", string(o.Order), "asc or desc")
	}
	if o.PageSize != nil && (*o.PageSize < 1 || *o.PageSize > securityReportMaxPageSize) {
		return invalidOption("pageSize", "page size", strconv.Itoa(*o.PageSize), "1 to 100")
	}
	if o.Page != nil && *o.Page < 0 {
		return invalidOption("page", "page", strconv.Itoa(*o.Page), "0 or greater")
	}
	if format == ReportFormatCSV && (o.Page != nil || o.PageSize != nil) {
		return fmt.Errorf("security report CSV does not support pagination")
	}
	pageSize := securityReportDefaultPageSize
	if o.PageSize != nil {
		pageSize = *o.PageSize
	}
	if o.Page != nil && *o.Page > math.MaxInt/pageSize {
		return invalidOption("page", "page", strconv.Itoa(*o.Page), "a supported page offset")
	}
	return nil
}

// params maps shared filters to the generated security report query parameters.
func (f SecurityReportFilters) params() fleetapi.GetV1ReportsSecurityVulnerabilitiesParams {
	return fleetapi.GetV1ReportsSecurityVulnerabilitiesParams{
		ComputeZoneIds:      optionalSlice(f.ComputeZoneIDs),
		NodeGroupIds:        optionalSlice(f.NodeGroupIDs),
		GpuTypes:            optionalSlice(f.GPUTypes),
		Severities:          optionalEnumSlice[fleetapi.ModelsSecurityVulnerabilitySeverity](f.Severities),
		ComponentTypes:      optionalEnumSlice[fleetapi.ModelsVulnerabilityComponent](f.ComponentTypes),
		VulnerabilitySearch: optionalTrimmedString(f.VulnerabilitySearch),
	}
}

// GetSecurityReport retrieves one JSON page or the server's CSV export.
func (c *Client) GetSecurityReport(ctx context.Context, opts SecurityReportOptions) (SecurityReport, error) {
	if err := opts.Validate(); err != nil {
		return SecurityReport{}, err
	}
	format := opts.Format
	if format == "" {
		format = ReportFormatJSON
	}
	params := opts.params()
	params.Format = optionalEnum[fleetapi.GetV1ReportsSecurityVulnerabilitiesParamsFormat](format)
	params.Page, params.PageSize = opts.Page, opts.PageSize
	params.SortBy = optionalEnum[fleetapi.GetV1ReportsSecurityVulnerabilitiesParamsSortBy](opts.SortBy)
	params.Order = optionalEnum[fleetapi.GetV1ReportsSecurityVulnerabilitiesParamsOrder](opts.Order)
	ctx, cancel := c.requestContext(ctx)
	defer cancel()
	resp, err := c.api.GetV1ReportsSecurityVulnerabilitiesWithResponse(ctx, &params, acceptReportFormat(format, false))
	if err != nil {
		return SecurityReport{}, err
	}
	if resp.StatusCode() != http.StatusOK {
		return SecurityReport{}, newAPIError(resp.StatusCode(), resp.Status(), resp.Body)
	}
	if format == ReportFormatCSV {
		csv, err := securityCSV(resp.HTTPResponse, resp.Body)
		return SecurityReport{RawCSV: csv}, err
	}
	var report SecurityReport
	if err := json.Unmarshal(resp.Body, &report); err != nil {
		return SecurityReport{}, err
	}
	if report.Vulnerabilities == nil {
		return SecurityReport{}, fmt.Errorf("security report response is missing the vulnerabilities array")
	}
	report.RawJSON = resp.Body
	return report, nil
}

// GetSecurityAffectedMachinesCSV retrieves the native CSV of machines affected by one CVE.
func (c *Client) GetSecurityAffectedMachinesCSV(ctx context.Context, vulnerability string, filters SecurityReportFilters) ([]byte, error) {
	if err := ValidateSecurityVulnerabilityID(vulnerability); err != nil {
		return nil, err
	}
	if err := filters.Validate(); err != nil {
		return nil, err
	}
	f := filters.params()
	format := fleetapi.GetV1ReportsSecurityVulnerabilityNodesParamsFormatCsv
	params := fleetapi.GetV1ReportsSecurityVulnerabilityNodesParams{
		ComputeZoneIds:      f.ComputeZoneIds,
		NodeGroupIds:        f.NodeGroupIds,
		GpuTypes:            f.GpuTypes,
		Severities:          f.Severities,
		ComponentTypes:      f.ComponentTypes,
		VulnerabilitySearch: f.VulnerabilitySearch,
		Format:              &format,
	}
	ctx, cancel := c.requestContext(ctx)
	defer cancel()
	resp, err := c.api.GetV1ReportsSecurityVulnerabilityNodesWithResponse(ctx, vulnerability, &params, acceptReportFormat(ReportFormatCSV, false))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, newAPIError(resp.StatusCode(), resp.Status(), resp.Body)
	}
	return securityCSV(resp.HTTPResponse, resp.Body)
}

// securityCSV preserves the original export and rejects a successful response containing another format.
func securityCSV(resp *http.Response, body []byte) ([]byte, error) {
	contentType := resp.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "text/csv" {
		return nil, fmt.Errorf("security report response has content type %q, expected text/csv", contentType)
	}
	return body, nil
}
