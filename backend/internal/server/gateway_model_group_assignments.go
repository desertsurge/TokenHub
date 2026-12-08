package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"
)

const maxModelGroupAssignmentRevision int64 = 9007199254740991

type GatewayModelGroupAssignment struct {
	ID                   string    `json:"id" gorm:"primaryKey"`
	TenantID             string    `json:"-" gorm:"uniqueIndex:idx_model_group_assignment_principal,priority:1;index"`
	TenantExternalID     string    `json:"tenant_id" gorm:"-"`
	ExternalPrincipalID  string    `json:"principal_id" gorm:"uniqueIndex:idx_model_group_assignment_principal,priority:2"`
	ResolutionStatus     string    `json:"resolution_status"`
	GroupID              string    `json:"group_id,omitempty"`
	GroupExternalID      string    `json:"group_external_id,omitempty"`
	GroupPolicyRevision  int64     `json:"group_policy_revision,omitempty"`
	SourceOrganizationID string    `json:"source_organization_id,omitempty"`
	ResolutionPath       []string  `json:"resolution_path" gorm:"serializer:json"`
	Reason               string    `json:"reason,omitempty"`
	RelationRevision     int64     `json:"relation_revision"`
	RequestID            string    `json:"request_id"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

type GatewayModelGroupAssignmentInput struct {
	RequestID            string    `json:"request_id"`
	TenantID             string    `json:"tenant_id"`
	PrincipalID          string    `json:"principal_id"`
	RelationRevision     int64     `json:"relation_revision"`
	ResolutionStatus     string    `json:"resolution_status"`
	GroupExternalID      string    `json:"group_external_id"`
	GroupPolicyRevision  int64     `json:"group_policy_revision"`
	SourceOrganizationID string    `json:"source_organization_id"`
	ResolutionPath       *[]string `json:"resolution_path"`
	Reason               string    `json:"reason"`
}

type GatewayModelGroupAssignmentCommand struct {
	RequestID            string
	TenantID             string
	PrincipalID          string
	RelationRevision     int64
	ResolutionStatus     string
	GroupExternalID      string
	GroupPolicyRevision  int64
	SourceOrganizationID string
	ResolutionPath       []string
	Reason               string
}

type GatewayModelGroupAssignmentResult struct {
	Outcome string                      `json:"outcome"`
	Data    GatewayModelGroupAssignment `json:"data"`
}

func (s *Server) handleGatewayModelGroupAssignments(w http.ResponseWriter, r *http.Request) {
	if !s.requireGatewayIntegrationToken(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, r, NewHTTPError(http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed"))
		return
	}
	var input GatewayModelGroupAssignmentInput
	if err := s.decodeJSON(w, r, &input); err != nil {
		writeError(w, r, err)
		return
	}
	if !s.requireGatewayIntegrationTenant(w, r, input.TenantID) {
		return
	}
	command, err := normalizeGatewayModelGroupAssignment(input)
	if err != nil {
		writeError(w, r, err)
		return
	}
	result, err := s.store.ApplyGatewayModelGroupAssignment(command)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleGatewayModelGroupAssignmentItem(w http.ResponseWriter, r *http.Request) {
	if !s.requireGatewayIntegrationToken(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, r, NewHTTPError(http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed"))
		return
	}
	principalID := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/internal/model-group-assignments/"))
	if principalID == "" || strings.Contains(principalID, "/") {
		writeError(w, r, NewHTTPError(http.StatusNotFound, "not_found", "Not found"))
		return
	}
	tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	if !s.requireGatewayIntegrationTenant(w, r, tenantID) {
		return
	}
	assignment, err := s.store.GetGatewayModelGroupAssignment(tenantID, principalID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": assignment})
}

func normalizeGatewayModelGroupAssignment(input GatewayModelGroupAssignmentInput) (GatewayModelGroupAssignmentCommand, error) {
	command := GatewayModelGroupAssignmentCommand{
		RequestID: strings.TrimSpace(input.RequestID), TenantID: strings.TrimSpace(input.TenantID),
		PrincipalID: strings.TrimSpace(input.PrincipalID), RelationRevision: input.RelationRevision,
		ResolutionStatus: strings.TrimSpace(input.ResolutionStatus), GroupExternalID: strings.TrimSpace(input.GroupExternalID),
		GroupPolicyRevision: input.GroupPolicyRevision, SourceOrganizationID: strings.TrimSpace(input.SourceOrganizationID),
		Reason: strings.TrimSpace(input.Reason),
	}
	if input.ResolutionPath == nil || command.RequestID == "" || len(command.RequestID) > 200 || command.TenantID == "" || len(command.TenantID) > 200 ||
		command.PrincipalID == "" || len(command.PrincipalID) > 200 || command.RelationRevision <= 0 || command.RelationRevision > maxModelGroupAssignmentRevision ||
		len(command.SourceOrganizationID) > 200 || len(command.Reason) > 200 || len(*input.ResolutionPath) > 100 {
		return GatewayModelGroupAssignmentCommand{}, invalidGatewayModelGroupAssignment("Assignment identity, revision, or path is invalid")
	}
	seen := make(map[string]bool, len(*input.ResolutionPath))
	for _, organizationID := range *input.ResolutionPath {
		organizationID = strings.TrimSpace(organizationID)
		if organizationID == "" || len(organizationID) > 200 || seen[organizationID] {
			return GatewayModelGroupAssignmentCommand{}, invalidGatewayModelGroupAssignment("Organization path is invalid")
		}
		seen[organizationID] = true
		command.ResolutionPath = append(command.ResolutionPath, organizationID)
	}
	if command.SourceOrganizationID != "" && !seen[command.SourceOrganizationID] {
		return GatewayModelGroupAssignmentCommand{}, invalidGatewayModelGroupAssignment("Source organization must be on the path")
	}
	if command.ResolutionStatus == "resolved" {
		if command.GroupExternalID == "" || len(command.GroupExternalID) > 200 || command.GroupPolicyRevision <= 0 ||
			command.GroupPolicyRevision > maxModelGroupAssignmentRevision || command.Reason != "" {
			return GatewayModelGroupAssignmentCommand{}, invalidGatewayModelGroupAssignment("Resolved assignment requires an active group and exact policy revision")
		}
	} else if command.ResolutionStatus != "denied" && command.ResolutionStatus != "pending_dependency" ||
		command.GroupExternalID != "" || command.GroupPolicyRevision != 0 || command.Reason == "" {
		return GatewayModelGroupAssignmentCommand{}, invalidGatewayModelGroupAssignment("Unavailable assignment must include a reason without a group")
	}
	return command, nil
}

func invalidGatewayModelGroupAssignment(message string) error {
	return NewHTTPError(http.StatusBadRequest, "invalid_model_group_assignment", message)
}

func gatewayModelGroupAssignmentDigest(command GatewayModelGroupAssignmentCommand) string {
	data, _ := json.Marshal(command)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func gatewayModelGroupAssignmentCorrelation(tenantID string, requestID string) string {
	digest := sha256.Sum256([]byte(tenantID + "\x00" + requestID))
	return "model_group_assignment:" + hex.EncodeToString(digest[:])
}

func (s *GormStore) GetGatewayModelGroupAssignment(tenantExternalID string, principalExternalID string) (GatewayModelGroupAssignment, error) {
	tenantExternalID = strings.TrimSpace(tenantExternalID)
	principalExternalID = strings.TrimSpace(principalExternalID)
	if tenantExternalID == "" || principalExternalID == "" {
		return GatewayModelGroupAssignment{}, invalidGatewayModelGroupAssignment("Tenant and principal are required")
	}
	var tenant GatewayTenant
	if err := s.db.First(&tenant, "external_tenant_id = ? AND status = ? AND deleted_at IS NULL", tenantExternalID, StatusActive).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return GatewayModelGroupAssignment{}, NewHTTPError(http.StatusNotFound, "model_group_assignment_not_found", "Assignment not found")
		}
		return GatewayModelGroupAssignment{}, err
	}
	var assignment GatewayModelGroupAssignment
	if err := s.db.First(&assignment, "tenant_id = ? AND external_principal_id = ?", tenant.ID, principalExternalID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return GatewayModelGroupAssignment{}, NewHTTPError(http.StatusNotFound, "model_group_assignment_not_found", "Assignment not found")
		}
		return GatewayModelGroupAssignment{}, err
	}
	assignment.TenantExternalID = tenantExternalID
	return assignment, nil
}

func (s *GormStore) ApplyGatewayModelGroupAssignment(command GatewayModelGroupAssignmentCommand) (GatewayModelGroupAssignmentResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result GatewayModelGroupAssignmentResult
	digest := gatewayModelGroupAssignmentDigest(command)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := s.lockScopeForUpdate(tx, "model_group_assignment_request", command.TenantID+":"+command.RequestID); err != nil {
			return err
		}
		if err := s.lockScopeForUpdate(tx, "model_group_assignment_principal", command.TenantID+":"+command.PrincipalID); err != nil {
			return err
		}
		var tenant GatewayTenant
		if err := tx.First(&tenant, "external_tenant_id = ? AND status = ? AND deleted_at IS NULL", command.TenantID, StatusActive).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return NewHTTPError(http.StatusConflict, "gateway_tenant_unavailable", "Gateway tenant projection is not active")
			}
			return err
		}
		correlationID := gatewayModelGroupAssignmentCorrelation(command.TenantID, command.RequestID)
		var previous AuditEvent
		if err := tx.First(&previous, "correlation_id = ? AND resource_type = ? AND status = ?", correlationID, "model_group_assignment", "success").Error; err == nil {
			var receipt struct {
				CommandDigest string                            `json:"command_digest"`
				Result        GatewayModelGroupAssignmentResult `json:"result"`
			}
			if err := json.Unmarshal([]byte(previous.AfterSnapshot), &receipt); err != nil {
				return NewHTTPError(http.StatusInternalServerError, "model_group_assignment_receipt_invalid", "Stored assignment receipt is invalid")
			}
			if receipt.CommandDigest != digest {
				return NewHTTPError(http.StatusConflict, "model_group_assignment_request_conflict", "Request ID was reused with different assignment data")
			}
			result = receipt.Result
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var current GatewayModelGroupAssignment
		err := tx.First(&current, "tenant_id = ? AND external_principal_id = ?", tenant.ID, command.PrincipalID).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && command.RelationRevision < current.RelationRevision {
			current.TenantExternalID = command.TenantID
			result = GatewayModelGroupAssignmentResult{Outcome: "ignored_stale", Data: current}
			return saveGatewayModelGroupAssignmentReceipt(tx, correlationID, digest, result, current)
		}
		if err == nil && command.RelationRevision == current.RelationRevision {
			return NewHTTPError(http.StatusConflict, "model_group_assignment_revision_conflict", "Assignment revision already exists")
		}
		groupID := ""
		if command.ResolutionStatus == "resolved" {
			var principal GatewayPrincipal
			if err := tx.First(&principal, "tenant_id = ? AND external_principal_id = ? AND status = ? AND deleted_at IS NULL", tenant.ID, command.PrincipalID, StatusActive).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return NewHTTPError(http.StatusConflict, "model_group_assignment_principal_unavailable", "Gateway principal projection is not active")
				}
				return err
			}
			var resources []AdminResource
			if err := tx.Where("kind = ?", "teams").Find(&resources).Error; err != nil {
				return err
			}
			for _, resource := range resources {
				if isGatewayModelPolicyGroup(resource) && stringField(resource.Fields, "tenant_id") == command.TenantID &&
					stringField(resource.Fields, "external_group_id") == command.GroupExternalID {
					if groupID != "" {
						return NewHTTPError(http.StatusConflict, "model_group_assignment_group_ambiguous", "Group identity is ambiguous")
					}
					if resource.Status != StatusActive || int64Field(resource.Fields, "policy_revision") != command.GroupPolicyRevision {
						return NewHTTPError(http.StatusConflict, "model_group_assignment_group_unavailable", "Group policy is not active at the requested revision")
					}
					groupID = resource.ID
				}
			}
			if groupID == "" {
				return NewHTTPError(http.StatusConflict, "model_group_assignment_group_unavailable", "Group is not available in the tenant")
			}
		}
		now := time.Now().UTC()
		before := current
		if current.ID == "" {
			current.ID = NewID("model_group_assignment")
			current.CreatedAt = now
		}
		current.TenantID = tenant.ID
		current.ExternalPrincipalID = command.PrincipalID
		current.ResolutionStatus = command.ResolutionStatus
		current.GroupID = groupID
		current.GroupExternalID = command.GroupExternalID
		current.GroupPolicyRevision = command.GroupPolicyRevision
		current.SourceOrganizationID = command.SourceOrganizationID
		current.ResolutionPath = append([]string{}, command.ResolutionPath...)
		current.Reason = command.Reason
		current.RelationRevision = command.RelationRevision
		current.RequestID = command.RequestID
		current.UpdatedAt = now
		if err := tx.Save(&current).Error; err != nil {
			return err
		}
		current.TenantExternalID = command.TenantID
		result = GatewayModelGroupAssignmentResult{Outcome: "applied", Data: current}
		return saveGatewayModelGroupAssignmentReceipt(tx, correlationID, digest, result, before)
	})
	if err != nil {
		return GatewayModelGroupAssignmentResult{}, err
	}
	return result, nil
}

func saveGatewayModelGroupAssignmentReceipt(tx *gorm.DB, correlationID string, digest string, result GatewayModelGroupAssignmentResult, before GatewayModelGroupAssignment) error {
	return tx.Create(&AuditEvent{
		ID: NewID("audit"), CorrelationID: correlationID, Action: "gateway_model_group_assignment_" + result.Outcome,
		ResourceType: "model_group_assignment", ResourceID: result.Data.ID, Status: "success",
		Message:        "Model group assignment command processed through the integration API",
		BeforeSnapshot: snapshotJSON(before), AfterSnapshot: snapshotJSON(map[string]any{
			"command_digest": digest, "result": result,
		}), CreatedAt: time.Now().UTC(),
	}).Error
}
