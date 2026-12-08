package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func modelGroupAssignmentFixture(t *testing.T) (*GormStore, http.Handler) {
	t.Helper()
	store := NewMemoryStore()
	if err := store.db.Create(&GatewayTenant{ID: "tenant-row-a", ExternalTenantID: "tenant-a", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&GatewayTenant{ID: "tenant-row-b", ExternalTenantID: "tenant-b", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&GatewayPrincipal{ID: "principal-row-a", TenantID: "tenant-row-a", ExternalPrincipalID: "person-a", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	for _, group := range []AdminResource{
		{ID: "group-a", Kind: "teams", Status: StatusActive, Fields: map[string]any{
			"resource_type": gatewayModelGroupResourceType, "managed_by": "lumen_model_group",
			"tenant_id": "tenant-a", "external_group_id": "research", "policy_revision": int64(3),
		}},
		{ID: "group-b", Kind: "teams", Status: StatusActive, Fields: map[string]any{
			"resource_type": gatewayModelGroupResourceType, "managed_by": "lumen_model_group",
			"tenant_id": "tenant-b", "external_group_id": "other", "policy_revision": int64(1),
		}},
	} {
		if err := store.db.Create(&group).Error; err != nil {
			t.Fatal(err)
		}
	}
	return store, NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
}

func assignmentInput(requestID string, revision int64) map[string]any {
	return map[string]any{
		"request_id": requestID, "tenant_id": "tenant-a", "principal_id": "person-a",
		"relation_revision": revision, "resolution_status": "resolved", "group_external_id": "research",
		"group_policy_revision": 3, "source_organization_id": "org-a",
		"resolution_path": []string{"org-a"},
	}
}

func TestGatewayModelGroupAssignmentsVersionedReadbackAndTombstone(t *testing.T) {
	store, app := modelGroupAssignmentFixture(t)
	created := doJSON(t, app, http.MethodPost, "/api/internal/model-group-assignments", assignmentInput("relation-1", 1), "integration_token")
	if created.Code != http.StatusOK {
		t.Fatalf("expected applied assignment, got %d: %s", created.Code, created.Body)
	}
	var result struct {
		Outcome string                      `json:"outcome"`
		Data    GatewayModelGroupAssignment `json:"data"`
	}
	if err := json.Unmarshal([]byte(created.Body), &result); err != nil {
		t.Fatal(err)
	}
	if result.Outcome != "applied" || result.Data.GroupID != "group-a" || result.Data.RelationRevision != 1 {
		t.Fatalf("unexpected assignment result: %+v", result)
	}
	if replay := doJSON(t, app, http.MethodPost, "/api/internal/model-group-assignments", assignmentInput("relation-1", 1), "integration_token"); replay.Code != http.StatusOK || replay.Body != created.Body {
		t.Fatalf("idempotent replay changed response: %d %s", replay.Code, replay.Body)
	}

	denied := assignmentInput("relation-2", 2)
	denied["resolution_status"] = "denied"
	denied["reason"] = "organization_binding_denied"
	delete(denied, "group_external_id")
	delete(denied, "group_policy_revision")
	if response := doJSON(t, app, http.MethodPost, "/api/internal/model-group-assignments", denied, "integration_token"); response.Code != http.StatusOK {
		t.Fatalf("expected denied tombstone, got %d: %s", response.Code, response.Body)
	}
	stale := doJSON(t, app, http.MethodPost, "/api/internal/model-group-assignments", assignmentInput("late-relation", 1), "integration_token")
	if stale.Code != http.StatusOK {
		t.Fatalf("expected stale event acknowledgement, got %d: %s", stale.Code, stale.Body)
	}
	var staleResult struct {
		Outcome string `json:"outcome"`
	}
	if err := json.Unmarshal([]byte(stale.Body), &staleResult); err != nil || staleResult.Outcome != "ignored_stale" {
		t.Fatalf("expected ignored_stale, got %s: %v", stale.Body, err)
	}
	read := doJSON(t, app, http.MethodGet, "/api/internal/model-group-assignments/person-a?tenant_id=tenant-a", nil, "integration_token")
	var readResult struct {
		Data GatewayModelGroupAssignment `json:"data"`
	}
	if err := json.Unmarshal([]byte(read.Body), &readResult); err != nil || read.Code != http.StatusOK || readResult.Data.ResolutionStatus != "denied" || readResult.Data.GroupID != "" || readResult.Data.RelationRevision != 2 {
		t.Fatalf("late event restored access: %d %s: %v", read.Code, read.Body, err)
	}
	var saved GatewayModelGroupAssignment
	if err := store.db.First(&saved, "tenant_id = ? AND external_principal_id = ?", "tenant-row-a", "person-a").Error; err != nil || saved.ResolutionStatus != "denied" {
		t.Fatalf("denied tombstone not persisted: %+v: %v", saved, err)
	}
}

func TestGatewayModelGroupAssignmentsRejectUnsafeCommands(t *testing.T) {
	_, app := modelGroupAssignmentFixture(t)
	unauthorized := doJSON(t, app, http.MethodPost, "/api/internal/model-group-assignments", assignmentInput("relation-1", 1), "bad_token")
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("expected integration auth, got %d", unauthorized.Code)
	}
	wrongGroup := assignmentInput("wrong-group", 1)
	wrongGroup["group_external_id"] = "other"
	if response := doJSON(t, app, http.MethodPost, "/api/internal/model-group-assignments", wrongGroup, "integration_token"); response.Code != http.StatusConflict {
		t.Fatalf("expected cross-tenant group rejection, got %d: %s", response.Code, response.Body)
	}
	wrongRevision := assignmentInput("wrong-revision", 1)
	wrongRevision["group_policy_revision"] = 2
	if response := doJSON(t, app, http.MethodPost, "/api/internal/model-group-assignments", wrongRevision, "integration_token"); response.Code != http.StatusConflict {
		t.Fatalf("expected policy revision rejection, got %d: %s", response.Code, response.Body)
	}
	invalid := assignmentInput("invalid", 1)
	invalid["resolution_status"] = "denied"
	invalid["reason"] = "organization_binding_denied"
	if response := doJSON(t, app, http.MethodPost, "/api/internal/model-group-assignments", invalid, "integration_token"); response.Code != http.StatusBadRequest {
		t.Fatalf("expected denied relation with a group to be rejected, got %d: %s", response.Code, response.Body)
	}
	unknownPerson := assignmentInput("unknown-person", 1)
	unknownPerson["principal_id"] = "person-missing"
	if response := doJSON(t, app, http.MethodPost, "/api/internal/model-group-assignments", unknownPerson, "integration_token"); response.Code != http.StatusConflict {
		t.Fatalf("expected unresolved principal to be rejected, got %d: %s", response.Code, response.Body)
	}
}

func TestGatewayModelGroupAssignmentsRejectConflictingReplays(t *testing.T) {
	_, app := modelGroupAssignmentFixture(t)
	first := assignmentInput("relation-1", 1)
	if response := doJSON(t, app, http.MethodPost, "/api/internal/model-group-assignments", first, "integration_token"); response.Code != http.StatusOK {
		t.Fatalf("initial assignment failed: %d %s", response.Code, response.Body)
	}
	changedRequest := assignmentInput("relation-1", 2)
	if response := doJSON(t, app, http.MethodPost, "/api/internal/model-group-assignments", changedRequest, "integration_token"); response.Code != http.StatusConflict {
		t.Fatalf("reused request ID accepted: %d %s", response.Code, response.Body)
	}
	changedRevision := assignmentInput("relation-2", 1)
	if response := doJSON(t, app, http.MethodPost, "/api/internal/model-group-assignments", changedRevision, "integration_token"); response.Code != http.StatusConflict {
		t.Fatalf("same revision with new request accepted: %d %s", response.Code, response.Body)
	}
	stale := assignmentInput("stale-request", 1)
	newer := assignmentInput("relation-2", 2)
	if response := doJSON(t, app, http.MethodPost, "/api/internal/model-group-assignments", newer, "integration_token"); response.Code != http.StatusOK {
		t.Fatalf("newer assignment failed: %d %s", response.Code, response.Body)
	}
	if response := doJSON(t, app, http.MethodPost, "/api/internal/model-group-assignments", stale, "integration_token"); response.Code != http.StatusOK {
		t.Fatalf("stale assignment not acknowledged: %d %s", response.Code, response.Body)
	}
	stale["relation_revision"] = int64(3)
	if response := doJSON(t, app, http.MethodPost, "/api/internal/model-group-assignments", stale, "integration_token"); response.Code != http.StatusConflict {
		t.Fatalf("stale request ID accepted with new content: %d %s", response.Code, response.Body)
	}
}

func TestGatewayModelGroupAssignmentsRequireSignedTenantScope(t *testing.T) {
	store, _ := modelGroupAssignmentFixture(t)
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", IntegrationContextSecret: "tenant_context_secret", SecretKey: "test_secret"}).Handler()
	request := func(method, path string, payload any, signedTenant string) *httptest.ResponseRecorder {
		t.Helper()
		var body []byte
		if payload != nil {
			var err error
			body, err = json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
		}
		httpRequest := httptest.NewRequest(method, path, bytes.NewReader(body))
		httpRequest.Header.Set("Authorization", "Bearer integration_token")
		if signedTenant != "" {
			httpRequest.Header.Set("X-Integration-Tenant-Id", signedTenant)
			httpRequest.Header.Set("X-Integration-Tenant-Signature", gatewayIntegrationTenantSignature("tenant_context_secret", method, strings.Split(path, "?")[0], signedTenant))
		}
		response := httptest.NewRecorder()
		app.ServeHTTP(response, httpRequest)
		return response
	}
	path := "/api/internal/model-group-assignments"
	for _, signedTenant := range []string{"", "tenant-b"} {
		if response := request(http.MethodPost, path, assignmentInput("relation-1", 1), signedTenant); response.Code != http.StatusUnauthorized {
			t.Fatalf("invalid tenant signature accepted: %d %s", response.Code, response.Body)
		}
	}
	if response := request(http.MethodPost, path, assignmentInput("relation-1", 1), "tenant-a"); response.Code != http.StatusOK {
		t.Fatalf("valid tenant signature rejected: %d %s", response.Code, response.Body)
	}
	readPath := path + "/person-a?tenant_id=tenant-a"
	if response := request(http.MethodGet, readPath, nil, "tenant-b"); response.Code != http.StatusUnauthorized {
		t.Fatalf("foreign tenant read accepted: %d %s", response.Code, response.Body)
	}
	if response := request(http.MethodGet, readPath, nil, "tenant-a"); response.Code != http.StatusOK {
		t.Fatalf("signed tenant read rejected: %d %s", response.Code, response.Body)
	}
}
