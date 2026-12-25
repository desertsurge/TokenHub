package server

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

var clientUsageZone = time.FixedZone("UTC+8", 8*3600)

type GatewayClientUsageFilter struct {
	Context          context.Context
	TenantID, UserID string
	From, Until      time.Time
	Attribution      bool
}

type GatewayClientUsage struct {
	UserID         string      `json:"userId"`
	Client         string      `json:"client"`
	Known          bool        `json:"known"`
	Model          string      `json:"model"`
	Date           string      `json:"date"`
	Last           time.Time   `json:"last"`
	Requests       int64       `json:"requests"`
	Errors         int64       `json:"errors"`
	Missing        int64       `json:"missing"`
	Input          int64       `json:"input"`
	Output         int64       `json:"output"`
	Tokens         int64       `json:"tokens"`
	Cost           float64     `json:"cost"`
	Failures       map[int]int `json:"failures,omitempty"`
	Versions       []string    `json:"versions,omitempty"`
	ProjectID      string      `json:"projectId,omitempty"`
	Project        string      `json:"project,omitempty"`
	OrganizationID string      `json:"organizationId,omitempty"`
	Organization   string      `json:"organization,omitempty"`
}

var numericClientVersion = regexp.MustCompile(`^[0-9]{1,5}(\.[0-9]{1,5}){1,3}$`)

func addClientVersion(versions []string, agent string) []string {
	fields := strings.Fields(agent)
	if len(fields) == 0 {
		return versions
	}
	_, version, ok := strings.Cut(fields[0], "/")
	if !ok || !numericClientVersion.MatchString(version) {
		return versions
	}
	position, found := slices.BinarySearch(versions, version)
	if found || position >= 3 {
		return versions
	}
	versions = slices.Insert(versions, position, version)
	return versions[:min(len(versions), 3)]
}

func gatewayClientName(agent string) (string, bool) {
	fields := strings.Fields(agent)
	if len(fields) == 0 {
		return "", false
	}
	product, _, _ := strings.Cut(fields[0], "/")
	if len(product) > 128 || !utf8.ValidString(product) || strings.ContainsAny(product, "()<>@,;:\\\"[]?={}") {
		return "", false
	}
	switch strings.ToLower(product) {
	case "codex_cli_rs", "codex-cli", "codex_cli":
		return "Codex CLI", true
	case "claude-cli", "claude-code", "claude_code":
		return "Claude Code", true
	case "lumen":
		return "Lumen", true
	case "luban", "luban-app":
		return "LuBan", true
	}
	return product, false
}

func (server *Server) handleGatewayClientUsage(writer http.ResponseWriter, request *http.Request) {
	if !server.requireGatewayIntegrationToken(writer, request) {
		return
	}
	if request.Method != http.MethodGet {
		writeError(writer, request, NewHTTPError(405, "method_not_allowed", "GET required"))
		return
	}
	query := request.URL.Query()
	tenant := strings.TrimSpace(query.Get("tenant_id"))
	if !server.requireGatewayIntegrationTenant(writer, request, tenant) {
		return
	}
	from, fromErr := time.ParseInLocation(time.DateOnly, query.Get("date_from"), clientUsageZone)
	to, toErr := time.ParseInLocation(time.DateOnly, query.Get("date_to"), clientUsageZone)
	user := strings.TrimSpace(query.Get("user_id"))
	if fromErr != nil || toErr != nil || from.After(to) || to.Sub(from) >= 30*24*time.Hour || (query.Has("user_id") && user == "") {
		writeError(writer, request, NewHTTPError(400, "invalid_client_usage_query", "Invalid user or date range (maximum 30 days)"))
		return
	}
	data, err := server.store.GetGatewayClientUsage(GatewayClientUsageFilter{Context: request.Context(), TenantID: tenant, UserID: user, From: from.UTC(), Until: to.AddDate(0, 0, 1).UTC(), Attribution: query.Get("attribution") == "1" && user == ""})
	if err != nil {
		writeError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"data": data})
}

func (store *GormStore) GetGatewayClientUsage(filter GatewayClientUsageFilter) ([]GatewayClientUsage, error) {
	if filter.TenantID == "" {
		return nil, NewHTTPError(400, "tenant_required", "Tenant ID required")
	}
	base := store.db.WithContext(filter.Context).Table("request_logs AS rl").
		Joins("JOIN api_keys AS ak ON ak.id = rl.api_key_id AND ak.managed_by = ? AND ak.tenant_external_id = ?", gatewayModelAccessKeyManagedBy, filter.TenantID).
		Where("rl.created_at >= ? AND rl.created_at < ?", filter.From, filter.Until)
	if filter.UserID != "" {
		base = base.Where("ak.principal_type = ? AND ak.principal_external_id = ?", "user", filter.UserID)
	}
	attribution := "'', '', '', ''"
	group := "rl.id, ak.principal_type, ak.principal_external_id, rl.user_agent, rl.model_name, rl.created_at, rl.status_code"
	if filter.Attribution && filter.UserID == "" {
		base = base.Joins("LEFT JOIN gateway_tenants AS gt ON gt.external_tenant_id = ak.tenant_external_id").
			Joins("LEFT JOIN gateway_projects AS gp ON gp.id = rl.project_id AND gp.tenant_id = gt.id").
			Joins("LEFT JOIN gateway_organizations AS org ON org.id = gp.organization_id AND org.tenant_id = gt.id")
		attribution = "COALESCE(gp.external_project_id,''), COALESCE(gp.name,''), COALESCE(org.external_organization_id,''), COALESCE(org.name,'')"
		group += ",gp.external_project_id,gp.name,org.external_organization_id,org.name"
	}
	rows, err := base.Joins("LEFT JOIN usage_records AS ur ON ur.request_id = rl.request_id AND ur.api_key_id = rl.api_key_id AND rl.request_id <> ''").
		Select(`CASE WHEN ak.principal_type='user' THEN COALESCE(ak.principal_external_id,'') ELSE '' END,
   COALESCE(rl.user_agent,''),COALESCE(rl.model_name,''),rl.created_at,rl.status_code,COUNT(ur.id),
   COALESCE(SUM(ur.input_tokens),0),COALESCE(SUM(ur.output_tokens),0),COALESCE(SUM(ur.total_tokens),0),COALESCE(SUM(ur.cost_usd),0),` + attribution).
		Group(group).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type bucket struct{ user, client, model, date, project, organization string }
	positions := make(map[bucket]int)
	result := make([]GatewayClientUsage, 0)
	for rows.Next() {
		var entry GatewayClientUsage
		var agent string
		var status, matched int
		if err := rows.Scan(&entry.UserID, &agent, &entry.Model, &entry.Last, &status, &matched, &entry.Input, &entry.Output, &entry.Tokens, &entry.Cost, &entry.ProjectID, &entry.Project, &entry.OrganizationID, &entry.Organization); err != nil {
			return nil, err
		}
		entry.Date = entry.Last.In(clientUsageZone).Format(time.DateOnly)
		entry.Client, entry.Known = gatewayClientName(agent)
		key := bucket{entry.UserID, entry.Client, entry.Model, entry.Date, entry.ProjectID, entry.OrganizationID}
		index, exists := positions[key]
		if !exists {
			if len(result) >= 50000 {
				return nil, NewHTTPError(422, "client_usage_range_too_large", "Select a shorter time range")
			}
			index = len(result)
			positions[key] = index
			result = append(result, GatewayClientUsage{UserID: entry.UserID, Client: entry.Client, Known: entry.Known, Model: entry.Model, Date: entry.Date,
				ProjectID: entry.ProjectID, Project: entry.Project, OrganizationID: entry.OrganizationID, Organization: entry.Organization})
		}
		item := &result[index]
		if entry.Client != "" {
			item.Versions = addClientVersion(item.Versions, agent)
		}
		item.Requests++
		if entry.Last.After(item.Last) {
			item.Last = entry.Last
		}
		if status >= 400 {
			item.Errors++
			if item.Failures == nil {
				item.Failures = make(map[int]int)
			}
			item.Failures[status]++
		} else if matched == 0 {
			item.Missing++
		}
		item.Input += entry.Input
		item.Output += entry.Output
		item.Tokens += entry.Tokens
		item.Cost += entry.Cost
	}
	return result, rows.Err()
}
