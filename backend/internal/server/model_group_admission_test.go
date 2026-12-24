package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestManagedUserCallUsesResolvedModelGroupAssignment(t *testing.T) {
	store := NewMemoryStore()
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	seedGatewayModelAccessKeyScope(t, app)
	store.AddModel(Model{ID: "model-group-allowed", Name: "model-group-allowed", Status: StatusActive})
	store.AddModel(Model{ID: "model-group-denied", Name: "model-group-denied", Status: StatusActive})

	if err := store.db.Create(&AdminResource{ID: "group-admission", Kind: "teams", Status: StatusActive, Fields: map[string]any{
		"resource_type": gatewayModelGroupResourceType, "managed_by": "lumen_model_group",
		"tenant_id": "tenant_01", "external_group_id": "admission", "policy_revision": int64(1),
		"model_access_mode": "restricted", "models": []string{"model-group-allowed"}, "is_default": true,
	}}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "assignment-admission", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 1,
		ResolutionStatus: "resolved", GroupExternalID: "admission", GroupPolicyRevision: 1,
		ResolutionPath: []string{"org-01"}, SourceOrganizationID: "org-01",
	}); err != nil {
		t.Fatal(err)
	}
	activateModelGroupEnforcementForTest(t, app, "tenant_01")
	created := createGatewayModelAccessKeyForTest(t, app, "admission-key", "user", "user_01")
	project, key, err := store.ValidateAPIKey(created.APIKey, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartCall(context.Background(), project, key, "model-group-allowed", 0); err != nil {
		t.Fatalf("resolved assignment should allow group model: %v", err)
	}
	if _, err := store.StartCall(context.Background(), project, key, "model-group-denied", 0); err == nil || AsHTTPError(err).Code != ErrModelNotAllowed.Code {
		t.Fatalf("group model restriction should reject model, got %v", err)
	}
	var updatedGroup AdminResource
	if err := store.db.First(&updatedGroup, "id = ?", "group-admission").Error; err != nil {
		t.Fatal(err)
	}
	updatedGroup.Fields["policy_revision"] = int64(2)
	updatedGroup.Fields["model_access_mode"] = "deny_all"
	updatedGroup.Fields["models"] = []string{}
	if err := store.db.Save(&updatedGroup).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartCall(context.Background(), project, key, "model-group-allowed", 0); err == nil || AsHTTPError(err).Code != "user_group_unresolved" {
		t.Fatalf("updated group policy must reject the stale assignment immediately: %v", err)
	}
	if err := store.db.Model(&AdminResource{}).Where("id = ?", "group-admission").Update("status", StatusDisabled).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartCall(context.Background(), project, key, "model-group-allowed", 0); err == nil || AsHTTPError(err).Code != "user_group_unresolved" {
		t.Fatalf("disabled group must revoke the old key immediately: %v", err)
	}
}

func TestGatewayModelGroupQuotaUsesTrustedAssignment(t *testing.T) {
	store := NewMemoryStore()
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	seedGatewayModelAccessKeyScope(t, app)
	store.AddModel(Model{ID: "model-quota", Name: "model-quota", Status: StatusActive})
	created := createGatewayModelAccessKeyForTest(t, app, "quota-key", "user", "user_01")
	_, key, err := store.ValidateAPIKey(created.APIKey, "")
	if err != nil {
		t.Fatal(err)
	}
	if group, err := gatewayModelGroupForUser(store.db, key); err != nil || group != nil {
		t.Fatalf("disabled enforcement must not apply a group quota: group=%+v err=%v", group, err)
	}
	if err := store.db.Create(&AdminResource{ID: "group-quota", Kind: "teams", Status: StatusActive, Fields: map[string]any{
		"resource_type": gatewayModelGroupResourceType, "managed_by": "lumen_model_group",
		"tenant_id": "tenant_01", "external_group_id": "quota", "policy_revision": int64(1),
		"model_access_mode": "restricted", "models": []string{"model-quota"}, "is_default": true,
		"quota_template": map[string]any{"daily_tokens": int64(100), "weekly_tokens": int64(500)},
	}}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "assignment-quota", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 1,
		ResolutionStatus: "resolved", GroupExternalID: "quota", GroupPolicyRevision: 1, ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	activateModelGroupEnforcementForTest(t, app, "tenant_01")
	group, err := gatewayModelGroupForUser(store.db, key)
	if err != nil || group == nil || group.QuotaTemplate.DailyTokens == nil || *group.QuotaTemplate.DailyTokens != 100 || group.QuotaTemplate.WeeklyTokens == nil || *group.QuotaTemplate.WeeklyTokens != 500 {
		t.Fatalf("trusted assignment did not resolve quota template: group=%+v err=%v", group, err)
	}
	project, _, err := store.ValidateAPIKey(created.APIKey, "")
	if err != nil {
		t.Fatal(err)
	}
	call, err := store.StartCall(context.Background(), project, key, "model-quota", 60)
	if err != nil {
		t.Fatalf("first group quota reservation should succeed: %v", err)
	}
	if _, err := store.StartCall(context.Background(), project, key, "model-quota", 50); err == nil || AsHTTPError(err).Code != "user_daily_quota_exceeded" {
		t.Fatalf("in-flight group quota should reject before provider dispatch: %v", err)
	}
	store.FinishCall(call, RouteSelection{}, Usage{TotalTokens: 20}, 200, "", "", "")
	if _, err := store.StartCall(context.Background(), project, key, "model-quota", 80); err != nil {
		t.Fatalf("settlement should release unused group quota: %v", err)
	}
	var settled modelGroupQuotaAdmission
	if err := store.db.First(&settled, "request_id = ?", call.RequestID).Error; err != nil || settled.Status != "settled" || settled.ActualTokens != 20 {
		t.Fatalf("call did not settle the durable group quota admission: %+v err=%v", settled, err)
	}
	if err := store.db.Model(&AdminResource{}).Where("id = ?", "group-quota").Update("status", StatusDisabled).Error; err != nil {
		t.Fatal(err)
	}
	if group, err := gatewayModelGroupForUser(store.db, key); err == nil || AsHTTPError(err).Code != "user_group_unresolved" || group != nil {
		t.Fatalf("unavailable group must not expose an executable quota: group=%+v err=%v", group, err)
	}
}

func TestGatewayModelGroupQuotaPreservesUsageWhenTemplateBecomesLimited(t *testing.T) {
	store := NewMemoryStore()
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	seedGatewayModelAccessKeyScope(t, app)
	store.AddModel(Model{ID: "model-quota-transition", Name: "model-quota-transition", Status: StatusActive})
	if err := store.db.Create(&AdminResource{ID: "group-quota-transition", Kind: "teams", Status: StatusActive, Fields: map[string]any{
		"resource_type": gatewayModelGroupResourceType, "managed_by": "lumen_model_group",
		"tenant_id": "tenant_01", "external_group_id": "quota-transition", "policy_revision": int64(1),
		"model_access_mode": "restricted", "models": []string{"model-quota-transition"}, "is_default": true,
		"quota_template": map[string]any{"daily_tokens": nil, "weekly_tokens": nil},
	}}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "assignment-quota-transition", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 1,
		ResolutionStatus: "resolved", GroupExternalID: "quota-transition", GroupPolicyRevision: 1, ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	activateModelGroupEnforcementForTest(t, app, "tenant_01")
	created := createGatewayModelAccessKeyForTest(t, app, "quota-transition-key", "user", "user_01")
	project, key, err := store.ValidateAPIKey(created.APIKey, "")
	if err != nil {
		t.Fatal(err)
	}
	call, err := store.StartCall(context.Background(), project, key, "model-quota-transition", 60)
	if err != nil {
		t.Fatalf("unlimited template should admit the call: %v", err)
	}
	store.FinishCall(call, RouteSelection{}, Usage{TotalTokens: 60}, 200, "", "", "")
	var resource AdminResource
	if err := store.db.First(&resource, "id = ?", "group-quota-transition").Error; err != nil {
		t.Fatal(err)
	}
	resource.Fields["quota_template"] = map[string]any{"daily_tokens": int64(100), "weekly_tokens": int64(100)}
	resource.Fields["policy_revision"] = int64(2)
	if err := store.db.Save(&resource).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "assignment-quota-transition-updated", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 2,
		ResolutionStatus: "resolved", GroupExternalID: "quota-transition", GroupPolicyRevision: 2, ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartCall(context.Background(), project, key, "model-quota-transition", 50); err == nil || AsHTTPError(err).Code != "user_daily_quota_exceeded" {
		t.Fatalf("new limit must include usage before the template was set: %v", err)
	}
}

func TestManagedUserCallRejectsMissingOrUnavailableModelGroupAssignment(t *testing.T) {
	store := NewMemoryStore()
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	seedGatewayModelAccessKeyScope(t, app)
	store.AddModel(Model{ID: "model-group-unresolved", Name: "model-group-unresolved", Status: StatusActive})
	created := createGatewayModelAccessKeyForTest(t, app, "unresolved-key", "user", "user_01")
	project, key, err := store.ValidateAPIKey(created.APIKey, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartCall(context.Background(), project, key, "model-group-unresolved", 0); err != nil {
		t.Fatalf("unmigrated tenant must retain legacy model restriction: %v", err)
	}
	if err := store.db.Create(&AdminResource{ID: "group-unresolved", Kind: "teams", Status: StatusActive, Fields: map[string]any{
		"resource_type": gatewayModelGroupResourceType, "managed_by": "lumen_model_group",
		"tenant_id": "tenant_01", "external_group_id": "unresolved", "policy_revision": int64(1),
		"model_access_mode": "restricted", "models": []string{"model-group-unresolved"}, "is_default": true,
	}}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "assignment-initial", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 1,
		ResolutionStatus: "resolved", GroupExternalID: "unresolved", GroupPolicyRevision: 1, ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	activateModelGroupEnforcementForTest(t, app, "tenant_01")
	for revision, status := range []string{"pending_dependency", "denied"} {
		command := GatewayModelGroupAssignmentCommand{
			RequestID: "assignment-" + status, TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: int64(revision + 2),
			ResolutionStatus: status, Reason: "group_not_resolved", ResolutionPath: []string{"org-01"},
		}
		if _, err := store.ApplyGatewayModelGroupAssignment(command); err != nil {
			t.Fatal(err)
		}
		_, callErr := store.StartCall(context.Background(), project, key, "model-group-unresolved", 0)
		if callErr == nil || AsHTTPError(callErr).Code != "user_group_unresolved" {
			t.Fatalf("assignment status %s should reject with user_group_unresolved, got %v", status, callErr)
		}
	}
}

func TestManagedUserGroupAssignmentCannotCrossTenantOrBypassAsyncAuthorization(t *testing.T) {
	store := NewMemoryStore()
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	seedGatewayModelAccessKeyScope(t, app)
	store.AddModel(Model{ID: "model-group-async", Name: "model-group-async", Status: StatusActive})
	created := createGatewayModelAccessKeyForTest(t, app, "async-group-key", "user", "user_01")
	project, key, err := store.ValidateAPIKey(created.APIKey, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&GatewayTenant{ID: "tenant-row-other", ExternalTenantID: "tenant-other", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&GatewayModelGroupAssignment{
		ID: "other-assignment", TenantID: "tenant-row-other", ExternalPrincipalID: "user_01",
		ResolutionStatus: "denied", RelationRevision: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartCall(context.Background(), project, key, "model-group-async", 0); err != nil {
		t.Fatalf("other tenant assignment must not restrict this key: %v", err)
	}
	if err := store.db.Create(&AdminResource{ID: "group-async", Kind: "teams", Status: StatusActive, Fields: map[string]any{
		"resource_type": gatewayModelGroupResourceType, "managed_by": "lumen_model_group",
		"tenant_id": "tenant_01", "external_group_id": "async", "policy_revision": int64(1),
		"model_access_mode": "restricted", "models": []string{"model-group-async"}, "is_default": true,
	}}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "allow-async", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 1,
		ResolutionStatus: "resolved", GroupExternalID: "async", GroupPolicyRevision: 1, ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	activateModelGroupEnforcementForTest(t, app, "tenant_01")
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "deny-async", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 2,
		ResolutionStatus: "denied", Reason: "organization_binding_denied", ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.AuthorizeAsyncJob(project.ID, key.ID, usageAttributionUserIDWithDB(store.db, key, project), "model-group-async", ""); err == nil || AsHTTPError(err).Code != "user_group_unresolved" {
		t.Fatalf("durable job read authorization ignored assignment tombstone: %v", err)
	}
}

func TestManagedUserCallRejectsMissingAssignmentAfterExplicitTenantActivation(t *testing.T) {
	store := NewMemoryStore()
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	seedGatewayModelAccessKeyScope(t, app)
	store.AddModel(Model{ID: "model-group-activation", Name: "model-group-activation", Status: StatusActive})
	created := createGatewayModelAccessKeyForTest(t, app, "activation-key", "user", "user_01")
	project, key, err := store.ValidateAPIKey(created.APIKey, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&AdminResource{ID: "group-activation", Kind: "teams", Status: StatusActive, Fields: map[string]any{
		"resource_type": gatewayModelGroupResourceType, "managed_by": "lumen_model_group",
		"tenant_id": "tenant_01", "external_group_id": "activation", "policy_revision": int64(1),
		"model_access_mode": "restricted", "models": []string{"model-group-activation"}, "is_default": true,
	}}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartCall(context.Background(), project, key, "model-group-activation", 0); err != nil {
		t.Fatalf("creating a group must not silently activate enforcement: %v", err)
	}
	response := doJSON(t, app, "PUT", "/api/internal/model-group-enforcement", map[string]any{
		"tenant_id": "tenant_01", "enabled": true, "requested_by": "user_01",
	}, "integration_token")
	if response.Code != 409 {
		t.Fatalf("activation without a complete assignment should fail preflight: %d %s", response.Code, response.Body)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "assignment-activation", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 1,
		ResolutionStatus: "resolved", GroupExternalID: "activation", GroupPolicyRevision: 1, ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	activateModelGroupEnforcementForTest(t, app, "tenant_01")
	if err := store.db.Exec("DELETE FROM gateway_model_group_assignments WHERE external_principal_id = ?", "user_01").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartCall(context.Background(), project, key, "model-group-activation", 0); err == nil || AsHTTPError(err).Code != "user_group_unresolved" {
		t.Fatalf("enabled tenant must fail closed without a user assignment: %v", err)
	}
}

func TestModelGroupEnforcementRejectsStaleGroupPolicyAssignment(t *testing.T) {
	store := NewMemoryStore()
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	seedGatewayModelAccessKeyScope(t, app)
	resource := AdminResource{ID: "group-revision-preflight", Kind: "teams", Status: StatusActive, Fields: map[string]any{
		"resource_type": gatewayModelGroupResourceType, "managed_by": "lumen_model_group",
		"tenant_id": "tenant_01", "external_group_id": "revision-preflight", "policy_revision": int64(1),
		"model_access_mode": "deny_all", "models": []string{}, "is_default": true,
	}}
	if err := store.db.Create(&resource).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "assignment-revision-1", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 1,
		ResolutionStatus: "resolved", GroupExternalID: "revision-preflight", GroupPolicyRevision: 1, ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	resource.Fields["policy_revision"] = int64(2)
	if err := store.db.Save(&resource).Error; err != nil {
		t.Fatal(err)
	}
	request := map[string]any{"tenant_id": "tenant_01", "enabled": true, "requested_by": "user_01"}
	if response := doJSON(t, app, "PUT", "/api/internal/model-group-enforcement", request, "integration_token"); response.Code != http.StatusConflict {
		t.Fatalf("stale assignment activated model group enforcement: %d %s", response.Code, response.Body)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "assignment-revision-2", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 2,
		ResolutionStatus: "resolved", GroupExternalID: "revision-preflight", GroupPolicyRevision: 2, ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	if response := doJSON(t, app, "PUT", "/api/internal/model-group-enforcement", request, "integration_token"); response.Code != http.StatusOK {
		t.Fatalf("refreshed assignment did not activate model group enforcement: %d %s", response.Code, response.Body)
	}
}

func TestManagedUserCallRejectsStaleGroupPolicyAssignment(t *testing.T) {
	store := NewMemoryStore()
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	seedGatewayModelAccessKeyScope(t, app)
	store.AddModel(Model{ID: "model-revision", Name: "model-revision", Status: StatusActive})
	resource := AdminResource{ID: "group-revision-call", Kind: "teams", Status: StatusActive, Fields: map[string]any{
		"resource_type": gatewayModelGroupResourceType, "managed_by": "lumen_model_group",
		"tenant_id": "tenant_01", "external_group_id": "revision-call", "policy_revision": int64(1),
		"model_access_mode": "restricted", "models": []string{"model-revision"}, "is_default": true,
	}}
	if err := store.db.Create(&resource).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "assignment-call-revision-1", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 1,
		ResolutionStatus: "resolved", GroupExternalID: "revision-call", GroupPolicyRevision: 1, ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	activateModelGroupEnforcementForTest(t, app, "tenant_01")
	created := createGatewayModelAccessKeyForTest(t, app, "revision-key", "user", "user_01")
	project, key, err := store.ValidateAPIKey(created.APIKey, "")
	if err != nil {
		t.Fatal(err)
	}
	resource.Fields["policy_revision"] = int64(2)
	if err := store.db.Save(&resource).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartCall(context.Background(), project, key, "model-revision", 0); err == nil || AsHTTPError(err).Code != "user_group_unresolved" {
		t.Fatalf("stale policy assignment must reject new calls: %v", err)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "assignment-call-revision-2", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 2,
		ResolutionStatus: "resolved", GroupExternalID: "revision-call", GroupPolicyRevision: 2, ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartCall(context.Background(), project, key, "model-revision", 0); err != nil {
		t.Fatalf("refreshed assignment must restore model access: %v", err)
	}
}

func TestManagedWorkloadCallIgnoresPersonalModelGroupAssignment(t *testing.T) {
	store := NewMemoryStore()
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	seedGatewayModelAccessKeyScope(t, app)
	store.AddModel(Model{ID: "model-group-workload", Name: "model-group-workload", Status: StatusActive})
	applyGatewayIntegrationEventForTest(t, app, gatewayIntegrationEvent("evt_group_workload", "workload.created", "workload", "application_group", "tenant_01", 1, map[string]interface{}{
		"externalId": "application_group", "projectExternalId": "project_01", "ownerExternalId": "user_01",
		"name": "Group workload", "workloadType": "application", "environment": "production", "status": "active",
	}))
	created := createGatewayModelAccessKeyForTest(t, app, "workload-group-key", "application", "application_group")
	project, key, err := store.ValidateAPIKey(created.APIKey, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&AdminResource{ID: "group-workload", Kind: "teams", Status: StatusActive, Fields: map[string]any{
		"resource_type": gatewayModelGroupResourceType, "managed_by": "lumen_model_group",
		"tenant_id": "tenant_01", "external_group_id": "workload", "policy_revision": int64(1),
		"model_access_mode": "deny_all", "models": []string{}, "is_default": true,
	}}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "workload-owner-denied", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 1,
		ResolutionStatus: "denied", Reason: "organization_binding_denied", ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	activateModelGroupEnforcementForTest(t, app, "tenant_01")
	if _, err := store.StartCall(context.Background(), project, key, "model-group-workload", 0); err != nil {
		t.Fatalf("service account should retain its existing model authorization: %v", err)
	}
}

func activateModelGroupEnforcementForTest(t *testing.T, app http.Handler, tenantID string) {
	t.Helper()
	response := doJSON(t, app, http.MethodPut, "/api/internal/model-group-enforcement", map[string]any{
		"tenant_id": tenantID, "enabled": true, "requested_by": "user_01",
	}, "integration_token")
	if response.Code != http.StatusOK {
		t.Fatalf("model group enforcement activation failed: %d %s", response.Code, response.Body)
	}
}

func TestModelGroupEnforcementRequiresSignedTenantAndSupportsReadbackAndRollback(t *testing.T) {
	store := NewMemoryStore()
	app := NewWithConfig(store, Config{
		IntegrationToken: "integration_token", IntegrationContextSecret: "tenant_context_secret", SecretKey: "test_secret",
	}).Handler()
	if err := store.db.Create(&GatewayTenant{ID: "signed-tenant-row", ExternalTenantID: "signed-tenant", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&GatewayPrincipal{ID: "signed-principal-row", TenantID: "signed-tenant-row", ExternalPrincipalID: "signed-user", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	request := func(method, path, tenantID, body string) *httptest.ResponseRecorder {
		t.Helper()
		httpRequest := httptest.NewRequest(method, path, strings.NewReader(body))
		httpRequest.Header.Set("Authorization", "Bearer integration_token")
		if tenantID != "" {
			httpRequest.Header.Set("X-Integration-Tenant-Id", tenantID)
			httpRequest.Header.Set("X-Integration-Tenant-Signature", gatewayIntegrationTenantSignature("tenant_context_secret", method, strings.Split(path, "?")[0], tenantID))
		}
		response := httptest.NewRecorder()
		app.ServeHTTP(response, httpRequest)
		return response
	}
	path := "/api/internal/model-group-enforcement"
	check := path + "?tenant_id=signed-tenant&preflight=true&requested_by=signed-user"
	if response := request(http.MethodGet, check, "other-tenant", ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("cross-tenant preflight accepted: %d", response.Code)
	}
	if response := request(http.MethodGet, check, "signed-tenant", ""); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"blocker":"default_group"`) {
		t.Fatalf("preflight did not report missing default: %d %s", response.Code, response.Body)
	}
	if response := request(http.MethodGet, path+"?tenant_id=signed-tenant", "", ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("unsigned enforcement read was accepted: %d %s", response.Code, response.Body)
	}
	if response := request(http.MethodGet, path+"?tenant_id=signed-tenant", "signed-tenant", ""); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"enabled":false`) {
		t.Fatalf("initial enforcement state was not readable: %d %s", response.Code, response.Body)
	}
	if response := request(http.MethodPut, path, "other-tenant", `{"tenant_id":"signed-tenant","enabled":false,"requested_by":"signed-user"}`); response.Code != http.StatusUnauthorized {
		t.Fatalf("cross-tenant enforcement write was accepted: %d %s", response.Code, response.Body)
	}
	if response := request(http.MethodPut, path, "signed-tenant", `{"tenant_id":"signed-tenant","enabled":true,"requested_by":"signed-user"}`); response.Code != http.StatusConflict {
		t.Fatalf("enforcement without a default group was accepted: %d %s", response.Code, response.Body)
	}
	if err := store.db.Create(&AdminResource{ID: "signed-default", Kind: "teams", Status: StatusActive, Fields: map[string]any{
		"resource_type": gatewayModelGroupResourceType, "managed_by": "lumen_model_group", "tenant_id": "signed-tenant",
		"external_group_id": "signed-group", "policy_revision": int64(1), "is_default": true,
		"model_access_mode": "deny_all", "models": []string{},
	}}).Error; err != nil {
		t.Fatal(err)
	}
	if response := request(http.MethodGet, check, "signed-tenant", ""); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"blocker":"missing_assignment"`) {
		t.Fatalf("preflight did not report missing assignment: %d %s", response.Code, response.Body)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "signed-assignment", TenantID: "signed-tenant", PrincipalID: "signed-user", RelationRevision: 1,
		ResolutionStatus: "denied", Reason: "organization_binding_denied", ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	if response := request(http.MethodGet, check, "signed-tenant", ""); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"blocker":null`) || !strings.Contains(response.Body.String(), `"enabled":false`) {
		t.Fatalf("preflight did not allow explicit denial: %d %s", response.Code, response.Body)
	}
	if response := request(http.MethodPut, path, "signed-tenant", `{"tenant_id":"signed-tenant","enabled":true,"requested_by":"signed-user"}`); response.Code != http.StatusOK {
		t.Fatalf("ready tenant was not activated: %d %s", response.Code, response.Body)
	}
	if response := request(http.MethodGet, path+"?tenant_id=signed-tenant", "signed-tenant", ""); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"enabled":true`) {
		t.Fatalf("activated state was not readable: %d %s", response.Code, response.Body)
	}
	if response := request(http.MethodPut, path, "signed-tenant", `{"tenant_id":"signed-tenant","enabled":false,"requested_by":"signed-user"}`); response.Code != http.StatusOK {
		t.Fatalf("rollback was rejected: %d %s", response.Code, response.Body)
	}
}
