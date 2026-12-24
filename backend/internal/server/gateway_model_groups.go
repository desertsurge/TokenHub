package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
)

const gatewayModelGroupResourceType = "model_policy_group"

type GatewayModelGroupQuotaTemplate struct {
	DailyTokens  *int64 `json:"daily_tokens"`
	WeeklyTokens *int64 `json:"weekly_tokens"`
}

type GatewayModelGroup struct {
	ID              string                         `json:"id"`
	TenantID        string                         `json:"tenant_id"`
	ExternalGroupID string                         `json:"external_group_id"`
	Code            string                         `json:"code"`
	Name            string                         `json:"name"`
	Description     string                         `json:"description"`
	Status          string                         `json:"status"`
	ModelAccessMode string                         `json:"model_access_mode"`
	Models          []string                       `json:"models"`
	QuotaTemplate   GatewayModelGroupQuotaTemplate `json:"quota_template"`
	PolicyRevision  int64                          `json:"policy_revision"`
	IsDefault       bool                           `json:"is_default"`
}

type GatewayModelGroupPage struct {
	Items    []GatewayModelGroup `json:"data"`
	Page     int                 `json:"page"`
	PageSize int                 `json:"page_size"`
	Total    int                 `json:"total"`
}

type GatewayModelGroupResolutionItem struct {
	ExternalGroupID string `json:"external_group_id"`
	Status          string `json:"status"`
	PolicyRevision  int64  `json:"policy_revision"`
	IsDefault       bool   `json:"is_default"`
}

type GatewayModelGroupResolutionSnapshot struct {
	PolicySnapshotRevision int64                             `json:"policy_snapshot_revision"`
	Groups                 []GatewayModelGroupResolutionItem `json:"groups"`
}

type GatewayModelGroupPolicyRevision struct {
	TenantExternalID string `gorm:"primaryKey"`
	Revision         int64
}

func (GatewayModelGroupPolicyRevision) TableName() string {
	return "gateway_model_group_policy_revisions"
}

type GatewayModelGroupListFilter struct {
	Name   string
	Status string
}

type GatewayModelGroupPolicyInput struct {
	RequestID        string          `json:"request_id"`
	TraceID          string          `json:"trace_id"`
	TenantExternalID string          `json:"tenant_id"`
	ExternalGroupID  string          `json:"external_group_id"`
	Code             string          `json:"code"`
	RequestedBy      string          `json:"requested_by"`
	ExpectedRevision int64           `json:"expected_revision"`
	Name             string          `json:"name"`
	Description      *string         `json:"description"`
	Status           string          `json:"status"`
	ModelAccessMode  string          `json:"model_access_mode"`
	Models           *[]string       `json:"models"`
	QuotaTemplate    json.RawMessage `json:"quota_template"`
	SetAsDefault     bool            `json:"set_as_default"`
}

type GatewayModelGroupPolicyCommand struct {
	RequestID        string
	TraceID          string
	TenantID         string
	ExternalGroupID  string
	Code             string
	RequestedBy      string
	ExpectedRevision int64
	Name             string
	Description      string
	Status           string
	ModelAccessMode  string
	Models           []string
	QuotaTemplate    GatewayModelGroupQuotaTemplate
	SetAsDefault     bool
}

func (s *Server) handleGatewayModelGroups(w http.ResponseWriter, r *http.Request) {
	if !s.requireGatewayIntegrationToken(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		page, err := positiveQueryInt(r.URL.Query().Get("page"), 1, 10_000)
		if err != nil {
			writeError(w, r, NewHTTPError(http.StatusBadRequest, "invalid_model_group_query", "Page is invalid"))
			return
		}
		pageSize, err := positiveQueryInt(r.URL.Query().Get("page_size"), 20, 100)
		if err != nil {
			writeError(w, r, NewHTTPError(http.StatusBadRequest, "invalid_model_group_query", "Page size is invalid"))
			return
		}
		tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
		if !s.requireGatewayIntegrationTenant(w, r, tenantID) {
			return
		}
		filter := GatewayModelGroupListFilter{
			Name: strings.TrimSpace(r.URL.Query().Get("name")), Status: strings.TrimSpace(r.URL.Query().Get("status")),
		}
		if utf8.RuneCountInString(filter.Name) > 200 || filter.Status != "" && filter.Status != StatusActive && filter.Status != StatusDisabled {
			writeError(w, r, NewHTTPError(http.StatusBadRequest, "invalid_model_group_query", "Model group filter is invalid"))
			return
		}
		result, err := s.store.ListGatewayModelGroups(tenantID, filter, page, pageSize)
		if err != nil {
			writeError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	case http.MethodPost:
		var request GatewayModelGroupPolicyInput
		if err := s.decodeJSON(w, r, &request); err != nil {
			writeError(w, r, err)
			return
		}
		if !s.requireGatewayIntegrationTenant(w, r, request.TenantExternalID) {
			return
		}
		command, err := normalizeGatewayModelGroupCommand(request, false)
		if err != nil {
			writeError(w, r, err)
			return
		}
		group, created, err := s.store.ApplyGatewayModelGroupPolicy(command, "")
		if err != nil {
			writeError(w, r, err)
			return
		}
		status := http.StatusCreated
		if !created {
			status = http.StatusOK
		}
		writeJSON(w, status, map[string]any{"data": group})
	default:
		writeError(w, r, NewHTTPError(http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed"))
	}
}

func (s *Server) handleGatewayModelGroupItem(w http.ResponseWriter, r *http.Request) {
	if !s.requireGatewayIntegrationToken(w, r) {
		return
	}
	groupID := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/internal/model-groups/"))
	if groupID == "" || strings.Contains(groupID, "/") {
		writeError(w, r, NewHTTPError(http.StatusNotFound, "not_found", "Not found"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
		if !s.requireGatewayIntegrationTenant(w, r, tenantID) {
			return
		}
		group, err := s.store.GetGatewayModelGroup(tenantID, groupID)
		if err != nil {
			writeError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": group})
	case http.MethodPatch:
		var request GatewayModelGroupPolicyInput
		if err := s.decodeJSON(w, r, &request); err != nil {
			writeError(w, r, err)
			return
		}
		if !s.requireGatewayIntegrationTenant(w, r, request.TenantExternalID) {
			return
		}
		command, err := normalizeGatewayModelGroupCommand(request, true)
		if err != nil {
			writeError(w, r, err)
			return
		}
		group, _, err := s.store.ApplyGatewayModelGroupPolicy(command, groupID)
		if err != nil {
			writeError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": group})
	default:
		writeError(w, r, NewHTTPError(http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed"))
	}
}

func (s *Server) handleGatewayModelGroupResolutionSnapshot(w http.ResponseWriter, r *http.Request) {
	if !s.requireGatewayIntegrationToken(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, r, NewHTTPError(http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed"))
		return
	}
	tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	if !s.requireGatewayIntegrationTenant(w, r, tenantID) {
		return
	}
	snapshot, err := s.store.GetGatewayModelGroupResolutionSnapshot(tenantID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

func normalizeGatewayModelGroupCommand(input GatewayModelGroupPolicyInput, update bool) (GatewayModelGroupPolicyCommand, error) {
	command := GatewayModelGroupPolicyCommand{
		RequestID:        strings.TrimSpace(input.RequestID),
		TraceID:          strings.TrimSpace(input.TraceID),
		TenantID:         strings.TrimSpace(input.TenantExternalID),
		ExternalGroupID:  strings.TrimSpace(input.ExternalGroupID),
		Code:             strings.TrimSpace(input.Code),
		RequestedBy:      strings.TrimSpace(input.RequestedBy),
		ExpectedRevision: input.ExpectedRevision,
		Name:             strings.TrimSpace(input.Name),
		Status:           strings.TrimSpace(input.Status),
		ModelAccessMode:  strings.TrimSpace(input.ModelAccessMode),
		SetAsDefault:     input.SetAsDefault,
	}
	if input.Description != nil {
		command.Description = strings.TrimSpace(*input.Description)
	}
	if input.Models != nil {
		command.Models = append([]string(nil), (*input.Models)...)
	}
	if command.RequestID == "" || len(command.RequestID) > 200 || command.TraceID == "" || len(command.TraceID) > 200 || command.TenantID == "" || len(command.TenantID) > 200 ||
		command.ExternalGroupID == "" || len(command.ExternalGroupID) > 200 || command.Code == "" || len(command.Code) > 100 ||
		command.RequestedBy == "" || len(command.RequestedBy) > 200 || command.Name == "" || utf8.RuneCountInString(command.Name) > 200 ||
		utf8.RuneCountInString(command.Description) > 500 || command.ExpectedRevision < 0 || input.Models == nil {
		return GatewayModelGroupPolicyCommand{}, invalidGatewayModelGroupRequest("Group identity, description, models, or revision is invalid")
	}
	if update && input.Description == nil {
		return GatewayModelGroupPolicyCommand{}, invalidGatewayModelGroupRequest("Description is required for a full group update")
	}
	if update && command.ExpectedRevision == 0 || !update && command.ExpectedRevision != 0 {
		return GatewayModelGroupPolicyCommand{}, invalidGatewayModelGroupRequest("Expected policy revision is invalid")
	}
	if command.Status != StatusActive && command.Status != StatusDisabled {
		return GatewayModelGroupPolicyCommand{}, invalidGatewayModelGroupRequest("Group status is invalid")
	}
	switch command.ModelAccessMode {
	case "restricted":
		if len(command.Models) == 0 {
			return GatewayModelGroupPolicyCommand{}, invalidGatewayModelGroupRequest("Restricted groups require at least one model")
		}
	case "deny_all":
		if len(command.Models) != 0 {
			return GatewayModelGroupPolicyCommand{}, invalidGatewayModelGroupRequest("Deny-all groups cannot include models")
		}
	default:
		return GatewayModelGroupPolicyCommand{}, invalidGatewayModelGroupRequest("Model access mode is invalid")
	}
	if len(command.Models) > 200 {
		return GatewayModelGroupPolicyCommand{}, invalidGatewayModelGroupRequest("Group model list is too large")
	}
	seen := make(map[string]bool, len(command.Models))
	for index, modelID := range command.Models {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" || len(modelID) > 200 || seen[modelID] {
			return GatewayModelGroupPolicyCommand{}, invalidGatewayModelGroupRequest("Group model identifiers must be unique and non-empty")
		}
		seen[modelID] = true
		command.Models[index] = modelID
	}
	sort.Strings(command.Models)
	quotaTemplate, err := parseGatewayModelGroupQuotaTemplate(input.QuotaTemplate)
	if err != nil {
		return GatewayModelGroupPolicyCommand{}, err
	}
	command.QuotaTemplate = quotaTemplate
	return command, nil
}

func parseGatewayModelGroupQuotaTemplate(raw json.RawMessage) (GatewayModelGroupQuotaTemplate, error) {
	if len(raw) == 0 {
		return GatewayModelGroupQuotaTemplate{}, invalidGatewayModelGroupRequest("Quota template is required")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil || len(fields) != 2 {
		return GatewayModelGroupQuotaTemplate{}, invalidGatewayModelGroupRequest("Quota template must define daily and weekly limits")
	}
	daily, err := parseNullableGatewayModelGroupLimit(fields["daily_tokens"])
	if err != nil {
		return GatewayModelGroupQuotaTemplate{}, err
	}
	weekly, err := parseNullableGatewayModelGroupLimit(fields["weekly_tokens"])
	if err != nil {
		return GatewayModelGroupQuotaTemplate{}, err
	}
	return GatewayModelGroupQuotaTemplate{DailyTokens: daily, WeeklyTokens: weekly}, nil
}

func parseNullableGatewayModelGroupLimit(raw json.RawMessage) (*int64, error) {
	if len(raw) == 0 {
		return nil, invalidGatewayModelGroupRequest("Quota template must include daily_tokens and weekly_tokens")
	}
	if string(raw) == "null" {
		return nil, nil
	}
	var limit int64
	if err := json.Unmarshal(raw, &limit); err != nil || limit <= 0 || limit > maxSafeTokenLimit {
		return nil, invalidGatewayModelGroupRequest("Token limits must be positive safe integers or null")
	}
	return &limit, nil
}

func invalidGatewayModelGroupRequest(message string) error {
	return NewHTTPError(http.StatusBadRequest, "invalid_model_group", message)
}

func gatewayModelGroupCommandDigest(command GatewayModelGroupPolicyCommand, operation string, groupID string) string {
	command.TraceID = ""
	commandBytes, _ := json.Marshal(struct {
		Operation string
		GroupID   string
		Command   GatewayModelGroupPolicyCommand
	}{Operation: operation, GroupID: strings.TrimSpace(groupID), Command: command})
	digest := sha256.Sum256(commandBytes)
	return hex.EncodeToString(digest[:])
}

func gatewayModelGroupAuditCorrelation(tenantID string, requestID string) string {
	digest := sha256.Sum256([]byte(tenantID + "\x00" + requestID))
	return "model_group:" + hex.EncodeToString(digest[:])
}

func (s *GormStore) ListGatewayModelGroups(tenantExternalID string, filter GatewayModelGroupListFilter, page int, pageSize int) (GatewayModelGroupPage, error) {
	tenantExternalID = strings.TrimSpace(tenantExternalID)
	if tenantExternalID == "" || page < 1 || page > 10_000 || pageSize < 1 || pageSize > 100 {
		return GatewayModelGroupPage{}, invalidGatewayModelGroupRequest("Tenant and page are required")
	}
	if err := s.gatewayModelGroupTenantActive(tenantExternalID); err != nil {
		return GatewayModelGroupPage{}, err
	}
	var groups []AdminResource
	if err := s.db.Where("kind = ?", "teams").Order("created_at asc, id asc").Find(&groups).Error; err != nil {
		return GatewayModelGroupPage{}, err
	}
	items := make([]GatewayModelGroup, 0)
	for _, resource := range groups {
		if !isGatewayModelPolicyGroup(resource) || stringField(resource.Fields, "tenant_id") != tenantExternalID {
			continue
		}
		group := gatewayModelGroupFromResource(resource)
		if filter.Status != "" && group.Status != filter.Status || filter.Name != "" && !strings.Contains(strings.ToLower(group.Name), strings.ToLower(filter.Name)) {
			continue
		}
		items = append(items, group)
	}
	total := len(items)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return GatewayModelGroupPage{Items: items[start:end], Page: page, PageSize: pageSize, Total: total}, nil
}

// GetGatewayModelGroupResolutionSnapshot reads a tenant's policy summary under the same scope lock as policy writes.
func (s *GormStore) GetGatewayModelGroupResolutionSnapshot(tenantExternalID string) (GatewayModelGroupResolutionSnapshot, error) {
	tenantExternalID = strings.TrimSpace(tenantExternalID)
	if tenantExternalID == "" {
		return GatewayModelGroupResolutionSnapshot{}, invalidGatewayModelGroupRequest("Tenant is required")
	}
	snapshot := GatewayModelGroupResolutionSnapshot{Groups: []GatewayModelGroupResolutionItem{}}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := s.lockScopeForSharedRead(tx, "model_group_tenant", tenantExternalID); err != nil {
			return err
		}
		var tenant GatewayTenant
		if err := tx.First(&tenant, "external_tenant_id = ? AND status = ? AND deleted_at IS NULL", tenantExternalID, StatusActive).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return NewHTTPError(http.StatusConflict, "gateway_tenant_unavailable", "Gateway tenant projection is not active")
			}
			return err
		}
		var policyRevision GatewayModelGroupPolicyRevision
		if err := tx.First(&policyRevision, "tenant_external_id = ?", tenantExternalID).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		snapshot.PolicySnapshotRevision = policyRevision.Revision
		var resources []AdminResource
		if err := tx.Where("kind = ?", "teams").Order("created_at asc, id asc").Find(&resources).Error; err != nil {
			return err
		}
		for _, resource := range resources {
			if !isGatewayModelPolicyGroup(resource) || stringField(resource.Fields, "tenant_id") != tenantExternalID {
				continue
			}
			group := gatewayModelGroupFromResource(resource)
			snapshot.Groups = append(snapshot.Groups, GatewayModelGroupResolutionItem{
				ExternalGroupID: group.ExternalGroupID,
				Status:          group.Status,
				PolicyRevision:  group.PolicyRevision,
				IsDefault:       group.IsDefault,
			})
		}
		return nil
	})
	return snapshot, err
}

func (s *GormStore) GetGatewayModelGroup(tenantExternalID string, groupID string) (GatewayModelGroup, error) {
	tenantExternalID = strings.TrimSpace(tenantExternalID)
	groupID = strings.TrimSpace(groupID)
	if tenantExternalID == "" || groupID == "" {
		return GatewayModelGroup{}, invalidGatewayModelGroupRequest("Tenant and group ID are required")
	}
	if err := s.gatewayModelGroupTenantActive(tenantExternalID); err != nil {
		return GatewayModelGroup{}, err
	}
	var resource AdminResource
	if err := s.db.First(&resource, "kind = ? AND id = ?", "teams", groupID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return GatewayModelGroup{}, NewHTTPError(http.StatusNotFound, "model_group_not_found", "Model group not found")
		}
		return GatewayModelGroup{}, err
	}
	if !isGatewayModelPolicyGroup(resource) || stringField(resource.Fields, "tenant_id") != tenantExternalID {
		return GatewayModelGroup{}, NewHTTPError(http.StatusNotFound, "model_group_not_found", "Model group not found")
	}
	return gatewayModelGroupFromResource(resource), nil
}

func (s *GormStore) ApplyGatewayModelGroupPolicy(command GatewayModelGroupPolicyCommand, groupID string) (GatewayModelGroup, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	groupID = strings.TrimSpace(groupID)
	operation := "create"
	if groupID != "" {
		operation = "update"
	}
	digest := gatewayModelGroupCommandDigest(command, operation, groupID)
	var result GatewayModelGroup
	created := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := s.lockScopeForUpdate(tx, "model_group_tenant", command.TenantID); err != nil {
			return err
		}
		var tenant GatewayTenant
		if err := tx.First(&tenant, "external_tenant_id = ? AND status = ? AND deleted_at IS NULL", command.TenantID, StatusActive).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return NewHTTPError(http.StatusConflict, "gateway_tenant_unavailable", "Gateway tenant projection is not active")
			}
			return err
		}
		if err := validateGatewayModelAccessKeyRequester(tx, tenant.ID, command.RequestedBy); err != nil {
			return err
		}
		var resources []AdminResource
		if err := tx.Where("kind = ?", "teams").Order("created_at asc, id asc").Find(&resources).Error; err != nil {
			return err
		}
		var previousCommand AuditEvent
		correlationID := gatewayModelGroupAuditCorrelation(command.TenantID, command.RequestID)
		if err := tx.Where("correlation_id = ? AND resource_type = ? AND status = ?", correlationID, "model_group", "success").First(&previousCommand).Error; err == nil {
			var previous struct {
				CommandDigest string            `json:"command_digest"`
				Group         GatewayModelGroup `json:"group"`
			}
			if err := json.Unmarshal([]byte(previousCommand.AfterSnapshot), &previous); err != nil {
				return NewHTTPError(http.StatusInternalServerError, "model_group_idempotency_unavailable", "Stored model group request result is invalid")
			}
			if previous.CommandDigest != digest {
				return NewHTTPError(http.StatusConflict, "model_group_request_conflict", "Request ID was already used with different group data")
			}
			result = previous.Group
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var current AdminResource
		var beforeGroup *GatewayModelGroup
		if groupID != "" {
			locked, err := lockAdminResourceForMutation(tx, "teams", groupID)
			if err != nil {
				if AsHTTPError(err).Status == http.StatusNotFound {
					return NewHTTPError(http.StatusNotFound, "model_group_not_found", "Model group not found")
				}
				return err
			}
			current = locked
			if !isGatewayModelPolicyGroup(current) || stringField(current.Fields, "tenant_id") != command.TenantID {
				return NewHTTPError(http.StatusNotFound, "model_group_not_found", "Model group not found")
			}
			if int64Field(current.Fields, "policy_revision") != command.ExpectedRevision {
				return NewHTTPError(http.StatusConflict, "model_group_revision_conflict", "Model group policy revision is stale")
			}
			previous := gatewayModelGroupFromResource(current)
			beforeGroup = &previous
			if stringField(current.Fields, "external_group_id") != command.ExternalGroupID || stringField(current.Fields, "code") != command.Code {
				return NewHTTPError(http.StatusConflict, "model_group_identity_conflict", "Model group identity cannot be changed")
			}
			if boolMapField(current.Fields, "is_default") && command.Status == StatusDisabled {
				return NewHTTPError(http.StatusConflict, "model_group_default_replacement_required", "Set another active group as default before disabling the current default")
			}
		} else {
			if command.ExpectedRevision != 0 {
				return invalidGatewayModelGroupRequest("New model groups must start at revision zero")
			}
		}
		if command.SetAsDefault && command.Status != StatusActive {
			return invalidGatewayModelGroupRequest("Only an active group can be the tenant default")
		}
		for _, resource := range resources {
			if !isGatewayModelPolicyGroup(resource) || stringField(resource.Fields, "tenant_id") != command.TenantID || resource.ID == current.ID {
				continue
			}
			if stringField(resource.Fields, "external_group_id") == command.ExternalGroupID || stringField(resource.Fields, "code") == command.Code {
				return NewHTTPError(http.StatusConflict, "model_group_identity_conflict", "External group ID and code must be unique within the tenant")
			}
		}
		if err := validateGatewayModelGroupModels(tx, command); err != nil {
			return err
		}
		var replacedDefaultsBefore []GatewayModelGroup
		var replacedDefaultsAfter []GatewayModelGroup
		if command.SetAsDefault {
			for _, resource := range resources {
				if !isGatewayModelPolicyGroup(resource) || stringField(resource.Fields, "tenant_id") != command.TenantID || resource.ID == current.ID || !boolMapField(resource.Fields, "is_default") {
					continue
				}
				replacedDefaultsBefore = append(replacedDefaultsBefore, gatewayModelGroupFromResource(resource))
				resource.Fields = cloneFields(resource.Fields)
				resource.Fields["is_default"] = false
				resource.Fields["policy_revision"] = int64Field(resource.Fields, "policy_revision") + 1
				resource.UpdatedAt = time.Now().UTC()
				if err := tx.Save(&resource).Error; err != nil {
					return err
				}
				replacedDefaultsAfter = append(replacedDefaultsAfter, gatewayModelGroupFromResource(resource))
			}
		}
		revision := int64(1)
		if groupID != "" {
			revision = command.ExpectedRevision + 1
		}
		isDefault := command.SetAsDefault
		if groupID != "" && !command.SetAsDefault {
			isDefault = boolMapField(current.Fields, "is_default")
		}
		fields := map[string]any{
			"resource_type":     gatewayModelGroupResourceType,
			"managed_by":        "lumen_model_group",
			"tenant_id":         command.TenantID,
			"external_group_id": command.ExternalGroupID,
			"code":              command.Code,
			"model_access_mode": command.ModelAccessMode,
			"models":            command.Models,
			"quota_template":    map[string]any{"daily_tokens": command.QuotaTemplate.DailyTokens, "weekly_tokens": command.QuotaTemplate.WeeklyTokens},
			"policy_revision":   revision,
			"is_default":        isDefault,
			"request_id":        command.RequestID,
			"request_digest":    digest,
			"requested_by":      command.RequestedBy,
		}
		now := time.Now().UTC()
		if groupID == "" {
			current = AdminResource{ID: NewID("team"), Kind: "teams", CreatedAt: now}
			created = true
		}
		current.Name = command.Name
		current.Description = command.Description
		current.Status = command.Status
		current.Fields = fields
		current.UpdatedAt = now
		if err := tx.Save(&current).Error; err != nil {
			if groupID == "" {
				return writeConflict(err, "model_group_identity_conflict", "Model group identity conflicts with an existing team")
			}
			return err
		}
		if err := bumpGatewayModelGroupPolicyRevision(tx, command.TenantID); err != nil {
			return err
		}
		beforeSnapshot := map[string]any{"group": beforeGroup}
		if len(replacedDefaultsBefore) > 0 {
			beforeSnapshot["replaced_defaults"] = replacedDefaultsBefore
		}
		afterSnapshot := map[string]any{"command_digest": digest, "request_id": command.RequestID, "trace_id": command.TraceID, "group": gatewayModelGroupFromResource(current), "replaced_defaults": replacedDefaultsAfter}
		if err := tx.Create(&AuditEvent{
			ID: NewID("audit"), ActorUserID: command.RequestedBy, CorrelationID: correlationID,
			Action: "gateway_model_group_" + operation, ResourceType: "model_group", ResourceID: current.ID, Status: "success",
			Message: "Model group policy changed through the integration API", BeforeSnapshot: snapshotJSON(beforeSnapshot),
			AfterSnapshot: snapshotJSON(afterSnapshot), CreatedAt: now,
		}).Error; err != nil {
			return err
		}
		result = gatewayModelGroupFromResource(current)
		return nil
	})
	if err != nil {
		return GatewayModelGroup{}, false, err
	}
	return result, created, nil
}

func bumpGatewayModelGroupPolicyRevision(tx *gorm.DB, tenantExternalID string) error {
	if err := tx.Exec(`INSERT INTO gateway_model_group_policy_revisions (tenant_external_id, revision)
		VALUES (?, 0) ON CONFLICT (tenant_external_id) DO NOTHING`, tenantExternalID).Error; err != nil {
		return err
	}
	return tx.Model(&GatewayModelGroupPolicyRevision{}).
		Where("tenant_external_id = ?", tenantExternalID).
		UpdateColumn("revision", gorm.Expr("revision + 1")).Error
}

func validateGatewayModelGroupModels(tx *gorm.DB, command GatewayModelGroupPolicyCommand) error {
	for _, modelID := range command.Models {
		var model Model
		if err := tx.First(&model, "id = ? AND status = ?", modelID, StatusActive).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return NewHTTPError(http.StatusBadRequest, "model_group_model_unavailable", fmt.Sprintf("Model %q is not active", modelID))
			}
			return err
		}
	}
	return nil
}

func isGatewayModelPolicyGroup(resource AdminResource) bool {
	return resource.Kind == "teams" && stringField(resource.Fields, "resource_type") == gatewayModelGroupResourceType && stringField(resource.Fields, "managed_by") == "lumen_model_group"
}

func hasGatewayModelPolicyGroupMarker(fields map[string]any) bool {
	return stringField(fields, "resource_type") == gatewayModelGroupResourceType || stringField(fields, "managed_by") == "lumen_model_group"
}

func boolMapField(fields map[string]any, key string) bool {
	value, ok := fields[key].(bool)
	return ok && value
}

func gatewayModelGroupFromResource(resource AdminResource) GatewayModelGroup {
	fields := resource.Fields
	quotaFields, _ := fields["quota_template"].(map[string]any)
	models, _ := fields["models"].([]any)
	if models == nil {
		if typed, ok := fields["models"].([]string); ok {
			for _, model := range typed {
				models = append(models, model)
			}
		}
	}
	modelIDs := make([]string, 0, len(models))
	for _, model := range models {
		if modelID, ok := model.(string); ok {
			modelIDs = append(modelIDs, modelID)
		}
	}
	return GatewayModelGroup{
		ID: resource.ID, TenantID: stringField(fields, "tenant_id"), ExternalGroupID: stringField(fields, "external_group_id"),
		Code: stringField(fields, "code"), Name: resource.Name, Description: resource.Description, Status: resource.Status,
		ModelAccessMode: stringField(fields, "model_access_mode"), Models: modelIDs,
		QuotaTemplate: GatewayModelGroupQuotaTemplate{
			DailyTokens:  nullableModelGroupLimit(quotaFields["daily_tokens"]),
			WeeklyTokens: nullableModelGroupLimit(quotaFields["weekly_tokens"]),
		},
		PolicyRevision: int64Field(fields, "policy_revision"), IsDefault: boolMapField(fields, "is_default"),
	}
}

func nullableModelGroupLimit(value any) *int64 {
	if value == nil {
		return nil
	}
	if typed, ok := value.(*int64); ok {
		return typed
	}
	limit := int64Field(map[string]any{"limit": value}, "limit")
	return &limit
}

func (s *GormStore) gatewayModelGroupTenantActive(tenantExternalID string) error {
	var tenant GatewayTenant
	if err := s.db.First(&tenant, "external_tenant_id = ? AND status = ? AND deleted_at IS NULL", tenantExternalID, StatusActive).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return NewHTTPError(http.StatusConflict, "gateway_tenant_unavailable", "Gateway tenant projection is not active")
		}
		return err
	}
	return nil
}
