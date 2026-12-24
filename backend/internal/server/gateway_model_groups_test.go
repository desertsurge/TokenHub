package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestGatewayModelGroupsAcceptUnicodeNamesWithinCharacterLimit(t *testing.T) {
	store := NewMemoryStore()
	store.db.Create(&GatewayTenant{ID: "tenant-row-unicode", ExternalTenantID: "tenant-unicode", Name: "Tenant", Status: StatusActive})
	store.db.Create(&GatewayPrincipal{ID: "principal-row-unicode", TenantID: "tenant-row-unicode", ExternalPrincipalID: "operator-unicode", Status: StatusActive})
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	name := strings.Repeat("研", 80)

	created := doJSON(t, app, http.MethodPost, "/api/internal/model-groups", map[string]any{
		"request_id": "create-unicode", "trace_id": "trace-unicode", "tenant_id": "tenant-unicode",
		"external_group_id": "external-unicode", "code": "unicode", "requested_by": "operator-unicode", "expected_revision": 0,
		"name": name, "description": "", "status": "active", "model_access_mode": "deny_all",
		"models": []string{}, "quota_template": map[string]any{"daily_tokens": nil, "weekly_tokens": nil},
	}, "integration_token")
	if created.Code != http.StatusCreated {
		t.Fatalf("expected a Unicode group name within 200 characters, got %d: %s", created.Code, created.Body)
	}

	listed := doJSON(t, app, http.MethodGet, "/api/internal/model-groups?tenant_id=tenant-unicode&name="+url.QueryEscape(name)+"&page=1&page_size=10", nil, "integration_token")
	if listed.Code != http.StatusOK {
		t.Fatalf("expected a Unicode group filter within 200 characters, got %d: %s", listed.Code, listed.Body)
	}
	var page struct {
		Data  []GatewayModelGroup `json:"data"`
		Total int                 `json:"total"`
	}
	if err := json.Unmarshal([]byte(listed.Body), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Data) != 1 || page.Data[0].Name != name {
		t.Fatalf("unexpected Unicode group page: %+v", page)
	}
}

func TestGatewayModelGroupsCreateReadAndUpdateWithinTenant(t *testing.T) {
	store := NewMemoryStore()
	store.AddModel(Model{ID: "model-group-chat", Name: "group-chat", Status: StatusActive})
	store.db.Create(&GatewayTenant{ID: "tenant-row-1", ExternalTenantID: "tenant-1", Name: "Tenant One", Status: StatusActive})
	store.db.Create(&GatewayTenant{ID: "tenant-row-2", ExternalTenantID: "tenant-2", Name: "Tenant Two", Status: StatusActive})
	store.db.Create(&GatewayPrincipal{ID: "principal-row-1", TenantID: "tenant-row-1", ExternalPrincipalID: "operator-1", Status: StatusActive})
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()

	createGroup := func(requestID string, externalID string, code string, isDefault bool) responseBody {
		return doJSON(t, app, http.MethodPost, "/api/internal/model-groups", map[string]any{
			"request_id": requestID, "trace_id": "trace-" + requestID, "tenant_id": "tenant-1",
			"external_group_id": externalID, "code": code, "requested_by": "operator-1", "expected_revision": 0,
			"name": code, "description": "", "status": "active", "model_access_mode": "restricted",
			"models": []string{"model-group-chat"}, "quota_template": map[string]any{"daily_tokens": 200000, "weekly_tokens": 1000000},
			"set_as_default": isDefault,
		}, "integration_token")
	}

	created := createGroup("create-a", "external-a", "research", true)
	if created.Code != http.StatusCreated {
		t.Fatalf("expected group creation, got %d: %s", created.Code, created.Body)
	}
	var first struct {
		Data struct {
			ID             string                         `json:"id"`
			TenantID       string                         `json:"tenant_id"`
			PolicyRevision int64                          `json:"policy_revision"`
			IsDefault      bool                           `json:"is_default"`
			QuotaTemplate  GatewayModelGroupQuotaTemplate `json:"quota_template"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(created.Body), &first); err != nil {
		t.Fatal(err)
	}
	if first.Data.ID == "" || first.Data.TenantID != "tenant-1" || first.Data.PolicyRevision != 1 || !first.Data.IsDefault {
		t.Fatalf("unexpected created group: %+v", first.Data)
	}
	if quota := first.Data.QuotaTemplate; quota.DailyTokens == nil || *quota.DailyTokens != 200000 || quota.WeeklyTokens == nil || *quota.WeeklyTokens != 1000000 {
		t.Fatalf("create response lost the quota template: %s", created.Body)
	}

	replayed := createGroup("create-a", "external-a", "research", true)
	if replayed.Code != http.StatusOK {
		t.Fatalf("expected an idempotent create replay, got %d: %s", replayed.Code, replayed.Body)
	}
	second := createGroup("create-b", "external-b", "engineering", true)
	if second.Code != http.StatusCreated {
		t.Fatalf("expected second group creation, got %d: %s", second.Code, second.Body)
	}
	snapshot := doJSON(t, app, http.MethodGet, "/api/internal/model-groups/resolution-snapshot?tenant_id=tenant-1", nil, "integration_token")
	if snapshot.Code != http.StatusOK {
		t.Fatalf("expected atomic group snapshot, got %d: %s", snapshot.Code, snapshot.Body)
	}
	var policySnapshot struct {
		PolicySnapshotRevision int64 `json:"policy_snapshot_revision"`
		Groups                 []struct {
			ExternalID string `json:"external_group_id"`
			Revision   int64  `json:"policy_revision"`
			IsDefault  bool   `json:"is_default"`
		} `json:"groups"`
	}
	if err := json.Unmarshal([]byte(snapshot.Body), &policySnapshot); err != nil {
		t.Fatal(err)
	}
	if policySnapshot.PolicySnapshotRevision != 2 || len(policySnapshot.Groups) != 2 || policySnapshot.Groups[0].ExternalID != "external-a" ||
		policySnapshot.Groups[0].Revision != 2 || policySnapshot.Groups[0].IsDefault ||
		policySnapshot.Groups[1].ExternalID != "external-b" || !policySnapshot.Groups[1].IsDefault {
		t.Fatalf("unexpected group resolution snapshot: %+v", policySnapshot)
	}

	listed := doJSON(t, app, http.MethodGet, "/api/internal/model-groups?tenant_id=tenant-1&page=1&page_size=10", nil, "integration_token")
	if listed.Code != http.StatusOK {
		t.Fatalf("expected tenant group page, got %d: %s", listed.Code, listed.Body)
	}
	var page struct {
		Data []struct {
			ID        string `json:"id"`
			IsDefault bool   `json:"is_default"`
		} `json:"data"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal([]byte(listed.Body), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Data) != 2 || page.Data[0].IsDefault || !page.Data[1].IsDefault {
		t.Fatalf("default group was not atomically replaced: %+v", page)
	}
	filtered := doJSON(t, app, http.MethodGet, "/api/internal/model-groups?tenant_id=tenant-1&name=research&status=active&page=1&page_size=10", nil, "integration_token")
	if filtered.Code != http.StatusOK {
		t.Fatalf("expected filtered model group page, got %d: %s", filtered.Code, filtered.Body)
	}
	var filteredPage struct {
		Data  []json.RawMessage `json:"data"`
		Total int               `json:"total"`
	}
	if err := json.Unmarshal([]byte(filtered.Body), &filteredPage); err != nil {
		t.Fatal(err)
	}
	if filteredPage.Total != 1 || len(filteredPage.Data) != 1 {
		t.Fatalf("server-side filters returned an unexpected page: %+v", filteredPage)
	}

	groupID := page.Data[0].ID
	updated := doJSON(t, app, http.MethodPatch, "/api/internal/model-groups/"+groupID, map[string]any{
		"request_id": "promote-a", "trace_id": "trace-promote-a", "tenant_id": "tenant-1",
		"external_group_id": "external-a", "code": "research", "requested_by": "operator-1", "expected_revision": 2,
		"name": "Research Updated", "description": "", "status": "active", "model_access_mode": "restricted",
		"models": []string{"model-group-chat"}, "quota_template": map[string]any{"daily_tokens": nil, "weekly_tokens": 1200000},
		"set_as_default": true,
	}, "integration_token")
	if updated.Code != http.StatusOK {
		t.Fatalf("expected group update, got %d: %s", updated.Code, updated.Body)
	}
	var edited struct {
		Data GatewayModelGroup `json:"data"`
	}
	if err := json.Unmarshal([]byte(updated.Body), &edited); err != nil {
		t.Fatal(err)
	}
	if quota := edited.Data.QuotaTemplate; quota.DailyTokens != nil || quota.WeeklyTokens == nil || *quota.WeeklyTokens != 1200000 {
		t.Fatalf("update response lost the unlimited daily or finite weekly limit: %s", updated.Body)
	}
	updatedSnapshot := doJSON(t, app, http.MethodGet, "/api/internal/model-groups/resolution-snapshot?tenant_id=tenant-1", nil, "integration_token")
	var updatedPolicySnapshot struct {
		PolicySnapshotRevision int64 `json:"policy_snapshot_revision"`
	}
	if err := json.Unmarshal([]byte(updatedSnapshot.Body), &updatedPolicySnapshot); err != nil {
		t.Fatal(err)
	}
	if updatedPolicySnapshot.PolicySnapshotRevision != 3 {
		t.Fatalf("expected tenant policy snapshot revision 3 after update, got %d", updatedPolicySnapshot.PolicySnapshotRevision)
	}

	stale := doJSON(t, app, http.MethodPatch, "/api/internal/model-groups/"+groupID, map[string]any{
		"request_id": "stale-a", "trace_id": "trace-stale-a", "tenant_id": "tenant-1",
		"external_group_id": "external-a", "code": "research", "requested_by": "operator-1", "expected_revision": 1,
		"name": "Research Stale", "description": "", "status": "active", "model_access_mode": "restricted",
		"models": []string{"model-group-chat"}, "quota_template": map[string]any{"daily_tokens": 250000, "weekly_tokens": 1200000},
	}, "integration_token")
	if stale.Code != http.StatusConflict {
		t.Fatalf("expected stale policy revision conflict, got %d: %s", stale.Code, stale.Body)
	}

	crossTenant := doJSON(t, app, http.MethodGet, "/api/internal/model-groups/"+groupID+"?tenant_id=tenant-2", nil, "integration_token")
	if crossTenant.Code != http.StatusNotFound {
		t.Fatalf("expected cross-tenant group to be hidden, got %d: %s", crossTenant.Code, crossTenant.Body)
	}

	if _, err := store.UpdateResource("teams", groupID, AdminResource{Name: "Manual overwrite"}); err == nil {
		t.Fatal("model policy groups must not be mutable through the generic team store")
	}
}

func TestGatewayModelGroupsRejectInvalidRequestsAndIntegrationCredentials(t *testing.T) {
	store := NewMemoryStore()
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	unauthorized := doJSON(t, app, http.MethodGet, "/api/internal/model-groups?tenant_id=tenant-1", nil, "admin_token")
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("expected integration authentication, got %d: %s", unauthorized.Code, unauthorized.Body)
	}
	invalidPage := doJSON(t, app, http.MethodGet, "/api/internal/model-groups?tenant_id=tenant-1&page_size=101", nil, "integration_token")
	if invalidPage.Code != http.StatusBadRequest {
		t.Fatalf("expected invalid group pagination rejection, got %d: %s", invalidPage.Code, invalidPage.Body)
	}
	invalidMethod := doJSON(t, app, http.MethodDelete, "/api/internal/model-groups", nil, "integration_token")
	if invalidMethod.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected method rejection, got %d: %s", invalidMethod.Code, invalidMethod.Body)
	}
}

func TestGatewayModelGroupsReplayAndDefaultAudit(t *testing.T) {
	store := NewMemoryStore()
	store.AddModel(Model{ID: "model-group-chat", Name: "group-chat", Status: StatusActive})
	for _, tenantID := range []string{"tenant-1", "tenant-2"} {
		if err := store.db.Create(&GatewayTenant{ID: "row-" + tenantID, ExternalTenantID: tenantID, Name: tenantID, Status: StatusActive}).Error; err != nil {
			t.Fatal(err)
		}
		if err := store.db.Create(&GatewayPrincipal{ID: "operator-" + tenantID, TenantID: "row-" + tenantID, ExternalPrincipalID: "operator", Status: StatusActive}).Error; err != nil {
			t.Fatal(err)
		}
	}
	limit := int64(100)
	command := GatewayModelGroupPolicyCommand{
		RequestID: "same-request", TraceID: "first-trace", TenantID: "tenant-1", ExternalGroupID: "external-a",
		Code: "research", RequestedBy: "operator", Name: "Research", Status: StatusActive,
		ModelAccessMode: "restricted", Models: []string{"model-group-chat"},
		QuotaTemplate: GatewayModelGroupQuotaTemplate{DailyTokens: &limit}, SetAsDefault: true,
	}
	first, created, err := store.ApplyGatewayModelGroupPolicy(command, "")
	if err != nil || !created {
		t.Fatalf("create first group: created=%v error=%v", created, err)
	}
	command.TraceID = "retry-trace"
	replayed, created, err := store.ApplyGatewayModelGroupPolicy(command, "")
	if err != nil || created || !reflect.DeepEqual(replayed, first) {
		t.Fatalf("replay must return original result: created=%v error=%v", created, err)
	}
	command.Name = "Changed"
	if _, _, err := store.ApplyGatewayModelGroupPolicy(command, ""); err == nil || AsHTTPError(err).Status != http.StatusConflict {
		t.Fatalf("changed replay must conflict: %v", err)
	}
	command.Name = "Research"
	command.TenantID = "tenant-2"
	command.ExternalGroupID = "external-b"
	command.Code = "engineering"
	if _, created, err := store.ApplyGatewayModelGroupPolicy(command, ""); err != nil || !created {
		t.Fatalf("same request ID in another tenant: created=%v error=%v", created, err)
	}
	command.TenantID = "tenant-1"
	command.ExpectedRevision = first.PolicyRevision
	if _, _, err := store.ApplyGatewayModelGroupPolicy(command, first.ID); err == nil || AsHTTPError(err).Status != http.StatusConflict {
		t.Fatalf("request ID reused across operations must conflict: %v", err)
	}
	command.RequestID = "replace-default"
	command.ExpectedRevision = 0
	command.ExternalGroupID = "external-c"
	command.Code = "design"
	second, created, err := store.ApplyGatewayModelGroupPolicy(command, "")
	if err != nil || !created || !second.IsDefault {
		t.Fatalf("replace default: created=%v error=%v", created, err)
	}
	var event AuditEvent
	correlationID := gatewayModelGroupAuditCorrelation("tenant-1", "replace-default")
	if err := store.db.First(&event, "correlation_id = ?", correlationID).Error; err != nil {
		t.Fatal(err)
	}
	var before, after struct {
		ReplacedDefaults []GatewayModelGroup `json:"replaced_defaults"`
	}
	if err := json.Unmarshal([]byte(event.BeforeSnapshot), &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(event.AfterSnapshot), &after); err != nil {
		t.Fatal(err)
	}
	if len(before.ReplacedDefaults) != 1 || !before.ReplacedDefaults[0].IsDefault || before.ReplacedDefaults[0].PolicyRevision != 1 ||
		len(after.ReplacedDefaults) != 1 || after.ReplacedDefaults[0].IsDefault || after.ReplacedDefaults[0].PolicyRevision != 2 {
		t.Fatalf("default audit must preserve both revisions: before=%+v after=%+v", before, after)
	}
	command.RequestID = "update-default"
	command.ExpectedRevision = second.PolicyRevision
	command.Name = "Design"
	command.SetAsDefault = false
	updated, _, err := store.ApplyGatewayModelGroupPolicy(command, second.ID)
	if err != nil || updated.PolicyRevision != 2 || !updated.IsDefault {
		t.Fatalf("update default group: group=%+v error=%v", updated, err)
	}
	command.TraceID = "update-retry-trace"
	replayedUpdate, _, err := store.ApplyGatewayModelGroupPolicy(command, second.ID)
	if err != nil || !reflect.DeepEqual(replayedUpdate, updated) {
		t.Fatalf("update replay must return original revision: group=%+v error=%v", replayedUpdate, err)
	}
	command.RequestID = "disable-default"
	command.ExpectedRevision = updated.PolicyRevision
	command.Status = StatusDisabled
	if _, _, err := store.ApplyGatewayModelGroupPolicy(command, second.ID); err == nil || AsHTTPError(err).Status != http.StatusConflict {
		t.Fatalf("default group must be replaced before disable: %v", err)
	}
}

func TestGatewayModelGroupsProtectGenericTeamMarkersAndTenantSignature(t *testing.T) {
	store := NewMemoryStore()
	team, err := store.CreateResourceChecked("teams", AdminResource{Name: "Ordinary team"})
	if err != nil {
		t.Fatal(err)
	}
	for _, fields := range []map[string]any{
		{"resource_type": gatewayModelGroupResourceType},
		{"managed_by": "lumen_model_group"},
	} {
		if _, err := store.UpdateResource("teams", team.ID, AdminResource{Fields: fields}); err == nil || AsHTTPError(err).Status != http.StatusConflict {
			t.Fatalf("generic team update accepted reserved marker: %v", err)
		}
		if _, err := store.CreateResourceChecked("teams", AdminResource{Name: "Spoofed group", Fields: fields}); err == nil || AsHTTPError(err).Status != http.StatusConflict {
			t.Fatalf("generic team create accepted reserved marker: %v", err)
		}
	}
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", IntegrationContextSecret: "context_secret", SecretKey: "test_secret"}).Handler()
	path := "/api/internal/model-groups?tenant_id=tenant-1"
	request := func(tenantID string, signature string) int {
		req := httptest.NewRequest(http.MethodGet, path, bytes.NewReader(nil))
		req.Header.Set("Authorization", "Bearer integration_token")
		req.Header.Set("X-Integration-Tenant-Id", tenantID)
		req.Header.Set("X-Integration-Tenant-Signature", signature)
		response := httptest.NewRecorder()
		app.ServeHTTP(response, req)
		return response.Code
	}
	validSignature := gatewayIntegrationTenantSignature("context_secret", http.MethodGet, "/api/internal/model-groups", "tenant-1")
	if status := request("tenant-1", ""); status != http.StatusUnauthorized {
		t.Fatalf("unsigned tenant request: %d", status)
	}
	if status := request("tenant-2", validSignature); status != http.StatusUnauthorized {
		t.Fatalf("foreign tenant signature: %d", status)
	}
	if status := request("tenant-1", validSignature); status != http.StatusConflict {
		t.Fatalf("valid signature must reach tenant availability check: %d", status)
	}
	snapshotPath := "/api/internal/model-groups/resolution-snapshot?tenant_id=tenant-1"
	snapshotRequest := func(signature string) int {
		req := httptest.NewRequest(http.MethodGet, snapshotPath, bytes.NewReader(nil))
		req.Header.Set("Authorization", "Bearer integration_token")
		req.Header.Set("X-Integration-Tenant-Id", "tenant-1")
		req.Header.Set("X-Integration-Tenant-Signature", signature)
		response := httptest.NewRecorder()
		app.ServeHTTP(response, req)
		return response.Code
	}
	if status := snapshotRequest(""); status != http.StatusUnauthorized {
		t.Fatalf("unsigned snapshot request: %d", status)
	}
	if status := snapshotRequest(gatewayIntegrationTenantSignature("context_secret", http.MethodGet, "/api/internal/model-groups/resolution-snapshot", "tenant-1")); status != http.StatusConflict {
		t.Fatalf("signed snapshot request must reach tenant availability check: %d", status)
	}
}
