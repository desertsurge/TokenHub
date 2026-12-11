package server

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestModelGroupPersonalQuotaOverridesUseOriginalKeyAndPreserveUsage(t *testing.T) {
	store, project, key := newModelGroupAsyncQuotaScope(t)
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	var tenant GatewayTenant
	if err := store.db.First(&tenant, "external_tenant_id = ?", "tenant_01").Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&GatewayPrincipal{ID: "personal-quota-admin", TenantID: tenant.ID, ExternalPrincipalID: "admin_01", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	apply := func(requestID string, revision int64, daily, weekly any) {
		t.Helper()
		response := doJSON(t, app, http.MethodPost, "/api/internal/user-quota-overrides", map[string]any{
			"request_id": requestID, "revision": revision, "tenant_id": "tenant_01", "principal_id": "user_01",
			"requested_by": "admin_01", "reason": "Capacity agreed offline", "daily_tokens": daily, "weekly_tokens": weekly,
		}, "integration_token")
		if response.Code != http.StatusOK {
			t.Fatalf("apply personal quota = %d %s", response.Code, response.Body)
		}
	}
	apply("personal-quota-raised", 1, map[string]any{"limit": 200}, map[string]any{"limit": 600})
	call, err := store.StartCall(context.Background(), project, key, "async-quota-model", 150)
	if err != nil {
		t.Fatalf("personal target limit must replace the lower group template: %v", err)
	}
	store.FinishCall(call, RouteSelection{}, Usage{TotalTokens: 120}, 200, "", "", "")
	apply("personal-quota-revoked", 2, nil, nil)
	if _, err := store.StartCall(context.Background(), project, key, "async-quota-model", 1); err == nil || AsHTTPError(err).Code != "user_daily_quota_exceeded" {
		t.Fatalf("reverting to the group template must preserve the same user's usage: %v", err)
	}
	apply("personal-quota-future", 3, map[string]any{"limit": 200}, map[string]any{"limit": 600})
	apply("personal-quota-expired", 4, map[string]any{"limit": 200, "expires_at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}, map[string]any{"limit": 600})
	if _, err := store.StartCall(context.Background(), project, key, "async-quota-model", 1); err == nil || AsHTTPError(err).Code != "user_daily_quota_exceeded" {
		t.Fatalf("expired personal field must immediately restore the template at admission: %v", err)
	}
	if _, err := store.StartCall(context.Background(), project, key, "outside-the-group", 1); err == nil || AsHTTPError(err).Code != ErrModelNotAllowed.Code {
		t.Fatalf("personal quota must not expand model access: %v", err)
	}
}
