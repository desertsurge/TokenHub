package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestGatewayUserQuotaGroupSnapshot(t *testing.T) {
	store := NewMemoryStore()
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	seedGatewayModelAccessKeyScope(t, app)
	const path = "/api/internal/user-quota?tenant_id=tenant_01&principal_id=user_01"
	read := func() map[string]any {
		t.Helper()
		response := doJSON(t, app, http.MethodGet, path+"&include_model_group=true", nil, "integration_token")
		var payload struct {
			Data struct {
				Group map[string]any `json:"model_group"`
			} `json:"data"`
		}
		if response.Code != 200 || json.Unmarshal([]byte(response.Body), &payload) != nil || payload.Data.Group == nil {
			t.Fatalf("expected a group snapshot: %s", response.Body)
		}
		return payload.Data.Group
	}
	if legacy := doJSON(t, app, http.MethodGet, path, nil, "integration_token"); strings.Contains(legacy.Body, "model_group") {
		t.Fatal("legacy client received new fields")
	}
	other := doJSON(t, app, http.MethodGet, "/api/internal/user-quota?tenant_id=tenant_02&principal_id=user_01&include_model_group=true", nil, "integration_token")
	if other.Code != http.StatusForbidden || !jsonBodyHasCode(other.Body, "gateway_membership_inactive") || strings.Contains(other.Body, "model_group") {
		t.Fatalf("unexpected cross-tenant snapshot: %d %s", other.Code, other.Body)
	}
	if group := read(); group["state"] != "disabled" || len(group) != 1 {
		t.Fatalf("disabled policy must not claim limits: %v", group)
	}
	store.AddModel(Model{ID: "self-model", Name: "Writing", Status: StatusActive})
	store.AddModel(Model{ID: "inactive-model", Name: "Archived", Status: StatusDisabled})
	created := createGatewayModelAccessKeyForTest(t, app, "self-key", "user", "user_01")
	if err := store.db.Create(&AdminResource{ID: "self-group", Name: "Engineering", Kind: "teams", Status: StatusActive, Fields: map[string]any{
		"resource_type": gatewayModelGroupResourceType, "managed_by": "lumen_model_group", "tenant_id": "tenant_01",
		"external_group_id": "self", "policy_revision": int64(1), "is_default": true,
		"model_access_mode": "restricted", "models": []string{"self-model", "inactive-model"},
		"quota_template": map[string]any{"daily_tokens": int64(100), "weekly_tokens": int64(500)},
	}}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "assignment-self", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 1,
		ResolutionStatus: "resolved", GroupExternalID: "self", GroupPolicyRevision: 1, ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	activateModelGroupEnforcementForTest(t, app, "tenant_01")
	expired, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	if err := store.db.Create(&GatewayUserQuotaOverride{TenantID: "tenant_01", PrincipalID: "user_01", Revision: 1,
		DailyTokens: &userQuotaTokenOverride{Limit: 10, ExpiresAt: &expired}, WeeklyTokens: &userQuotaTokenOverride{Limit: 300, ExpiresAt: &future},
	}).Error; err != nil {
		t.Fatal(err)
	}
	project, key, err := store.ValidateAPIKey(created.APIKey, "")
	if err != nil {
		t.Fatal(err)
	}
	call, err := store.StartCall(context.Background(), project, key, "Writing", 60)
	if err != nil {
		t.Fatal(err)
	}
	group := read()
	if group["state"] != "active" || group["name"] != "Engineering" || len(group["models"].([]any)) != 1 || group["models"].([]any)[0] != "Writing" {
		t.Fatalf("unexpected group: %v", group)
	}
	day, week := group["daily"].(map[string]any), group["weekly"].(map[string]any)
	if day["source"] != "group" || day["limit"] != float64(100) || day["used"] != float64(60) || week["source"] != "personal" || week["limit"] != float64(300) || week["expires_at"] == nil {
		t.Fatalf("unexpected limits: %v", group)
	}
	store.FinishCall(call, RouteSelection{}, Usage{TotalTokens: 20}, 200, "", "", "")
	if week := read()["weekly"].(map[string]any); week["used"] != float64(20) {
		t.Fatalf("expected settled usage: %v", week)
	}
	if err := store.db.Model(&AdminResource{}).Where("id = ?", "self-group").Update("status", StatusDisabled).Error; err != nil {
		t.Fatal(err)
	}
	if group := read(); group["state"] != "unresolved" || len(group) != 1 {
		t.Fatalf("stale group leaked: %v", group)
	}
}
