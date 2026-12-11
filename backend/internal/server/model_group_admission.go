package server

import (
	"errors"
	"net/http"
	"strings"

	"gorm.io/gorm"
)

func authorizeGatewayModelGroup(tx *gorm.DB, key APIKey, modelName string) error {
	allowedIDs, err := gatewayModelGroupAllowedModelIDs(tx, key)
	if err != nil {
		return err
	}
	if allowedIDs == nil {
		return nil
	}
	if len(allowedIDs) == 0 {
		return ErrModelNotAllowed
	}
	var model Model
	if err := tx.First(&model, "name = ? AND status = ?", modelName, StatusActive).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrModelNotAllowed
		}
		return err
	}
	if _, ok := allowedIDs[model.ID]; ok {
		return nil
	}
	return ErrModelNotAllowed
}

// gatewayModelGroupAllowedModelIDs returns nil only when group enforcement does not apply.
// An empty non-nil set means the enabled group denies every model.
func gatewayModelGroupAllowedModelIDs(tx *gorm.DB, key APIKey) (map[string]struct{}, error) {
	group, err := gatewayModelGroupForUser(tx, key)
	if err != nil || group == nil {
		return nil, err
	}
	if group.ModelAccessMode == "deny_all" {
		return map[string]struct{}{}, nil
	}
	if group.ModelAccessMode != "restricted" {
		return nil, NewHTTPError(http.StatusForbidden, "user_group_unresolved", "User model group policy is unavailable")
	}
	allowedIDs := make(map[string]struct{}, len(group.Models))
	for _, modelID := range group.Models {
		allowedIDs[modelID] = struct{}{}
	}
	return allowedIDs, nil
}

func gatewayModelGroupForUser(tx *gorm.DB, key APIKey) (*GatewayModelGroup, error) {
	if key.ManagedBy != gatewayModelAccessKeyManagedBy || key.PrincipalType != "user" {
		return nil, nil
	}
	tenantID := strings.TrimSpace(key.TenantExternalID)
	principalID := strings.TrimSpace(key.PrincipalExternalID)
	if tenantID == "" || principalID == "" {
		return nil, ErrAPIKeyDisabled
	}
	var tenant GatewayTenant
	if err := tx.First(&tenant, "external_tenant_id = ? AND status = ? AND deleted_at IS NULL", tenantID, StatusActive).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAPIKeyDisabled
		}
		return nil, err
	}
	enabled, err := gatewayModelGroupEnforcementEnabled(tx, tenant.ID)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, nil
	}
	var assignment GatewayModelGroupAssignment
	if err := tx.First(&assignment, "tenant_id = ? AND external_principal_id = ?", tenant.ID, principalID).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		return nil, NewHTTPError(http.StatusForbidden, "user_group_unresolved", "User model group assignment is unavailable")
	}
	if assignment.ResolutionStatus != "resolved" || assignment.GroupID == "" {
		return nil, NewHTTPError(http.StatusForbidden, "user_group_unresolved", "User model group assignment is unavailable")
	}
	var resource AdminResource
	if err := tx.First(&resource, "id = ? AND kind = ?", assignment.GroupID, "teams").Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NewHTTPError(http.StatusForbidden, "user_group_unresolved", "User model group is unavailable")
		}
		return nil, err
	}
	if !isGatewayModelPolicyGroup(resource) || stringField(resource.Fields, "tenant_id") != tenantID ||
		stringField(resource.Fields, "external_group_id") != assignment.GroupExternalID || resource.Status != StatusActive {
		return nil, NewHTTPError(http.StatusForbidden, "user_group_unresolved", "User model group is unavailable")
	}
	group := gatewayModelGroupFromResource(resource)
	if group.PolicyRevision != assignment.GroupPolicyRevision {
		return nil, NewHTTPError(http.StatusForbidden, "user_group_unresolved", "User model group assignment is stale")
	}
	return &group, nil
}
