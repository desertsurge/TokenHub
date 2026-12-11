package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestManagedUserModelCatalogMatchesEnabledGroupAdmission(t *testing.T) {
	store := NewMemoryStore()
	if err := SeedDemoData(store); err != nil {
		t.Fatal(err)
	}
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	seedGatewayModelAccessKeyScope(t, app)
	store.AddModel(Model{ID: "group-hidden-model", Name: "group-hidden-model", Status: StatusActive})
	store.AddRoute(ModelRoute{ModelName: "group-hidden-model", ProviderID: "prv_mock", ProviderModel: "group-hidden-model", Status: StatusActive})
	created := createGatewayModelAccessKeyForTest(t, app, "catalog-group-key", "user", "user_01")
	_, key, err := store.ValidateAPIKey(created.APIKey, "")
	if err != nil {
		t.Fatal(err)
	}

	before := doJSON(t, app, http.MethodGet, "/v1/models", nil, created.APIKey)
	if before.Code != http.StatusOK || !strings.Contains(before.Body, `"id":"group-hidden-model"`) {
		t.Fatalf("legacy model catalog should remain unchanged before activation: %d %s", before.Code, before.Body)
	}
	if err := store.db.Create(&AdminResource{ID: "catalog-group", Kind: "teams", Status: StatusActive, Fields: map[string]any{
		"resource_type": gatewayModelGroupResourceType, "managed_by": "lumen_model_group",
		"tenant_id": "tenant_01", "external_group_id": "catalog", "policy_revision": int64(1),
		"model_access_mode": "restricted", "models": []string{"gpt-4.1-mini"}, "is_default": true,
	}}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "catalog-assignment", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 1,
		ResolutionStatus: "resolved", GroupExternalID: "catalog", GroupPolicyRevision: 1, ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	activateModelGroupEnforcementForTest(t, app, "tenant_01")

	visible := doJSON(t, app, http.MethodGet, "/v1/models", nil, created.APIKey)
	if visible.Code != http.StatusOK || !strings.Contains(visible.Body, `"id":"gpt-4.1-mini"`) || strings.Contains(visible.Body, `"id":"group-hidden-model"`) {
		t.Fatalf("enabled model catalog should match the group model set: %d %s", visible.Code, visible.Body)
	}
	if models := store.AccessibleModels(key); modelListContains(models, "group-hidden-model") {
		t.Fatalf("store catalog exposed a model denied by the group: %+v", models)
	}
	hidden := doJSON(t, app, http.MethodGet, "/v1/models/group-hidden-model", nil, created.APIKey)
	if hidden.Code != http.StatusNotFound {
		t.Fatalf("group-denied model detail should be hidden: %d %s", hidden.Code, hidden.Body)
	}
	var group AdminResource
	if err := store.db.First(&group, "id = ?", "catalog-group").Error; err != nil {
		t.Fatal(err)
	}
	group.Fields["policy_revision"] = int64(2)
	if err := store.db.Save(&group).Error; err != nil {
		t.Fatal(err)
	}
	if models := store.AccessibleModels(key); len(models) != 0 {
		t.Fatalf("stale assignment exposed models after a group policy change: %+v", models)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "catalog-refreshed", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 2,
		ResolutionStatus: "resolved", GroupExternalID: "catalog", GroupPolicyRevision: 2, ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	if models := store.AccessibleModels(key); !modelListContains(models, "gpt-4.1-mini") {
		t.Fatalf("refreshed assignment did not restore the permitted model: %+v", models)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "catalog-denied", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 3,
		ResolutionStatus: "denied", Reason: "organization_binding_denied", ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	if models := store.AccessibleModels(key); len(models) != 0 {
		t.Fatalf("denied assignment should have an empty catalog: %+v", models)
	}
}
