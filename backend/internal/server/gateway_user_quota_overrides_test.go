package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func quotaOverrideInput(requestID string, revision int64) map[string]any {
	return map[string]any{
		"request_id": requestID, "revision": revision, "tenant_id": "tenant-a", "principal_id": "person-a",
		"requested_by": "admin-a", "reason": "Agreed capacity adjustment",
		"daily_tokens": nil, "weekly_tokens": map[string]any{"limit": int64(150)},
	}
}

func TestGatewayUserQuotaOverridesVersionedDeliveryAndReadback(t *testing.T) {
	store, app := modelGroupAssignmentFixture(t)
	t.Cleanup(func() { _ = store.Close() })
	if err := store.db.Create(&GatewayPrincipal{ID: "quota-admin-a", TenantID: "tenant-row-a", ExternalPrincipalID: "admin-a", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	post := func(input map[string]any, status int, code string) map[string]any {
		t.Helper()
		response := doJSON(t, app, http.MethodPost, "/api/internal/user-quota-overrides", input, "integration_token")
		if response.Code != status || code != "" && !jsonBodyHasCode(response.Body, code) {
			t.Fatalf("override response = %d %s, want %d %s", response.Code, response.Body, status, code)
		}
		var result map[string]any
		if err := json.Unmarshal([]byte(response.Body), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := quotaOverrideInput("quota-command-1", 1)
	result := post(first, http.StatusOK, "")
	if result["outcome"] != "applied" || result["data"].(map[string]any)["revision"] != float64(1) {
		t.Fatalf("unexpected override receipt: %+v", result)
	}
	second := quotaOverrideInput("quota-command-2", 2)
	second["daily_tokens"] = map[string]any{"limit": int64(90)}
	post(second, http.StatusOK, "")
	post(first, http.StatusOK, "")
	conflictingReplay := quotaOverrideInput("quota-command-1", 1)
	conflictingReplay["weekly_tokens"] = map[string]any{"limit": int64(160)}
	post(conflictingReplay, http.StatusConflict, "user_quota_override_request_conflict")
	post(quotaOverrideInput("quota-conflicting-revision", 2), http.StatusConflict, "user_quota_override_revision_conflict")
	third := quotaOverrideInput("quota-command-3", 3)
	third["weekly_tokens"] = nil
	post(third, http.StatusOK, "")
	stale := post(quotaOverrideInput("quota-late-command", 1), http.StatusOK, "")
	if stale["outcome"] != "ignored_stale" || stale["data"].(map[string]any)["revision"] != float64(3) {
		t.Fatalf("stale command replaced the revoke snapshot: %+v", stale)
	}
	read := doJSON(t, app, http.MethodGet, "/api/internal/user-quota-overrides/person-a?tenant_id=tenant-a", nil, "integration_token")
	var readback struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(read.Body), &readback); err != nil || read.Code != http.StatusOK || readback.Data["revision"] != float64(3) || readback.Data["daily_tokens"] != nil || readback.Data["weekly_tokens"] != nil {
		t.Fatalf("revoke readback = %d %s: %v", read.Code, read.Body, err)
	}
	foreign := doJSON(t, app, http.MethodGet, "/api/internal/user-quota-overrides/person-a?tenant_id=tenant-b", nil, "integration_token")
	if foreign.Code != http.StatusNotFound {
		t.Fatalf("foreign tenant read = %d %s", foreign.Code, foreign.Body)
	}
	var audits int64
	if err := store.db.Model(&AuditEvent{}).Where("resource_type = ? AND actor_user_id = ?", "user_quota_override", "admin-a").Count(&audits).Error; err != nil || audits != 4 {
		t.Fatalf("expected one receipt per accepted command, audits=%d err=%v", audits, err)
	}
}

func TestGatewayUserQuotaOverridesReadOpaquePrincipalID(t *testing.T) {
	store, app := modelGroupAssignmentFixture(t)
	t.Cleanup(func() { _ = store.Close() })
	if err := store.db.Create(&GatewayPrincipal{ID: "quota-admin-a", TenantID: "tenant-row-a", ExternalPrincipalID: "admin-a", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&GatewayPrincipal{ID: "principal-opaque", TenantID: "tenant-row-a", ExternalPrincipalID: "person/a+b", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	input := quotaOverrideInput("quota-opaque", 1)
	input["principal_id"] = "person/a+b"
	if response := doJSON(t, app, http.MethodPost, "/api/internal/user-quota-overrides", input, "integration_token"); response.Code != http.StatusOK {
		t.Fatalf("opaque principal write = %d %s", response.Code, response.Body)
	}
	read := doJSON(t, app, http.MethodGet, "/api/internal/user-quota-overrides/person%2Fa%2Bb?tenant_id=tenant-a", nil, "integration_token")
	if read.Code != http.StatusOK || !strings.Contains(read.Body, `"principal_id":"person/a+b"`) {
		t.Fatalf("opaque principal read = %d %s", read.Code, read.Body)
	}
}

func TestGatewayUserQuotaOverridesRejectStaleForeignActor(t *testing.T) {
	store, app := modelGroupAssignmentFixture(t)
	t.Cleanup(func() { _ = store.Close() })
	if err := store.db.Create(&GatewayPrincipal{ID: "quota-admin-a", TenantID: "tenant-row-a", ExternalPrincipalID: "admin-a", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	if response := doJSON(t, app, http.MethodPost, "/api/internal/user-quota-overrides", quotaOverrideInput("quota-current", 2), "integration_token"); response.Code != http.StatusOK {
		t.Fatalf("current override = %d %s", response.Code, response.Body)
	}
	stale := quotaOverrideInput("quota-stale-foreign", 1)
	stale["requested_by"] = "person-b"
	response := doJSON(t, app, http.MethodPost, "/api/internal/user-quota-overrides", stale, "integration_token")
	if response.Code != http.StatusForbidden {
		t.Fatalf("stale foreign actor response = %d %s", response.Code, response.Body)
	}
}

func TestGatewayUserQuotaOverridesRejectUnsafeSnapshots(t *testing.T) {
	store, app := modelGroupAssignmentFixture(t)
	t.Cleanup(func() { _ = store.Close() })
	if err := store.db.Create(&GatewayPrincipal{ID: "quota-admin-a", TenantID: "tenant-row-a", ExternalPrincipalID: "admin-a", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	for _, testCase := range []struct {
		name   string
		change func(map[string]any)
		status int
	}{
		{"missing-field", func(input map[string]any) { delete(input, "daily_tokens") }, 400},
		{"zero-limit", func(input map[string]any) { input["daily_tokens"] = map[string]any{"limit": 0} }, 400},
		{"invalid-expiry", func(input map[string]any) {
			input["weekly_tokens"] = map[string]any{"limit": 100, "expires_at": "tomorrow"}
		}, 400},
		{"unknown-field", func(input map[string]any) { input["scheduled_at"] = "2027-01-01T00:00:00Z" }, 400},
		{"missing-reason", func(input map[string]any) { input["reason"] = " " }, 400},
		{"self-change", func(input map[string]any) { input["requested_by"] = "person-a" }, 403},
		{"foreign-actor", func(input map[string]any) { input["requested_by"] = "person-b" }, 403},
		{"missing-target", func(input map[string]any) { input["principal_id"] = "absent" }, 409},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			input := quotaOverrideInput(testCase.name, 1)
			testCase.change(input)
			response := doJSON(t, app, http.MethodPost, "/api/internal/user-quota-overrides", input, "integration_token")
			if response.Code != testCase.status {
				t.Fatalf("unsafe snapshot response = %d %s, want %d", response.Code, response.Body, testCase.status)
			}
		})
	}
}

func TestGatewayUserQuotaOverridesRequireSignedIntegrationTenant(t *testing.T) {
	store, _ := modelGroupAssignmentFixture(t)
	t.Cleanup(func() { _ = store.Close() })
	if err := store.db.Create(&GatewayPrincipal{ID: "quota-admin-a", TenantID: "tenant-row-a", ExternalPrincipalID: "admin-a", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	app := NewWithConfig(store, Config{AdminToken: "admin_token", IntegrationToken: "integration_token", IntegrationContextSecret: "tenant_secret", SecretKey: "test_secret"}).Handler()
	body, err := json.Marshal(quotaOverrideInput("signed-override", 1))
	if err != nil {
		t.Fatal(err)
	}
	for _, testCase := range []struct {
		token, tenant string
		status        int
	}{{"admin_token", "tenant-a", 401}, {"integration_token", "", 401}, {"integration_token", "tenant-b", 401}, {"integration_token", "tenant-a", 200}} {
		request := httptest.NewRequest(http.MethodPost, "/api/internal/user-quota-overrides", bytes.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+testCase.token)
		if testCase.tenant != "" {
			request.Header.Set("X-Integration-Tenant-Id", testCase.tenant)
			request.Header.Set("X-Integration-Tenant-Signature", gatewayIntegrationTenantSignature("tenant_secret", request.Method, request.URL.Path, testCase.tenant))
		}
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		if response.Code != testCase.status {
			t.Fatalf("signed override response = %d %s, want %d", response.Code, response.Body, testCase.status)
		}
	}
	read := httptest.NewRequest(http.MethodGet, "/api/internal/user-quota-overrides/person-a?tenant_id=tenant-a", nil)
	read.Header.Set("Authorization", "Bearer integration_token")
	read.Header.Set("X-Integration-Tenant-Id", "tenant-b")
	read.Header.Set("X-Integration-Tenant-Signature", gatewayIntegrationTenantSignature("tenant_secret", read.Method, strings.Split(read.URL.String(), "?")[0], "tenant-b"))
	response := httptest.NewRecorder()
	app.ServeHTTP(response, read)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("foreign signature read = %d %s", response.Code, response.Body)
	}
	read.Header.Set("X-Integration-Tenant-Id", "tenant-a")
	read.Header.Set("X-Integration-Tenant-Signature", gatewayIntegrationTenantSignature("tenant_secret", read.Method, read.URL.Path, "tenant-a"))
	response = httptest.NewRecorder()
	app.ServeHTTP(response, read)
	if response.Code != http.StatusOK {
		t.Fatalf("signed read = %d %s", response.Code, response.Body)
	}
}

func TestGatewayUserQuotaOverridesRollBackWhenAuditFails(t *testing.T) {
	store, app := modelGroupAssignmentFixture(t)
	t.Cleanup(func() { _ = store.Close() })
	if err := store.db.Create(&GatewayPrincipal{ID: "quota-admin-a", TenantID: "tenant-row-a", ExternalPrincipalID: "admin-a", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Exec(`CREATE TRIGGER fail_quota_override_audit BEFORE INSERT ON audit_events
		WHEN NEW.resource_type = 'user_quota_override'
		BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`).Error; err != nil {
		t.Fatal(err)
	}
	response := doJSON(t, app, http.MethodPost, "/api/internal/user-quota-overrides", quotaOverrideInput("quota-failed-audit", 1), "integration_token")
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("failed audit accepted = %d %s", response.Code, response.Body)
	}
	read := doJSON(t, app, http.MethodGet, "/api/internal/user-quota-overrides/person-a?tenant_id=tenant-a", nil, "integration_token")
	if read.Code != http.StatusNotFound {
		t.Fatalf("failed audit left a personal override: %d %s", read.Code, read.Body)
	}
}
