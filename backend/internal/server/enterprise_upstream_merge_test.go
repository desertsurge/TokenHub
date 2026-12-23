package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"testing"

	"tokenhub/backend/internal/dbschema"
)

func TestEnterpriseUpstreamMigrationsPreserveDeployedManifest(t *testing.T) {
	raw, err := os.ReadFile("testdata/enterprise-v18-manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var deployed dbschema.Manifest
	if err := json.Unmarshal(raw, &deployed); err != nil {
		t.Fatal(err)
	}
	sqlite, err := dbschema.SQLiteBaselineStatements()
	if err != nil {
		t.Fatal(err)
	}
	postgres, err := dbschema.PostgresBaselineStatements()
	if err != nil {
		t.Fatal(err)
	}
	current, err := dbschema.BuildManifest(SchemaMigrationRegistry(), map[dbschema.Dialect][]string{
		dbschema.DialectSQLite: sqlite, dbschema.DialectPostgres: postgres,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(current.Baselines, deployed.Baselines) {
		t.Fatal("the deployed enterprise baselines must remain immutable")
	}
	const upstreamExpansions, governanceExpansions = 15, 8
	if len(current.Migrations) != len(deployed.Migrations)+upstreamExpansions+governanceExpansions {
		t.Fatalf("expected 15 upstream and 8 governance expansions, got %d migrations", len(current.Migrations))
	}
	for i, old := range deployed.Migrations {
		if current.Migrations[i] != old {
			t.Fatalf("deployed migration changed: got %+v, want %+v", current.Migrations[i], old)
		}
	}
}

func TestEnterpriseDefaultUserQuotaKeepsTenantAndAdmissionTimezone(t *testing.T) {
	store, project, keyA, keyB := setupUserQuotaTest(t, nil)
	t.Cleanup(func() { _ = store.Close() })
	quotaTestClock(t, store, "2026-09-30T16:15:00Z")
	setQuotaTimezone(t, store, "Asia/Shanghai")
	for i, key := range []*APIKey{&keyA, &keyB} {
		key.TenantExternalID = []string{"tenant-a", "tenant-b"}[i]
		if err := store.db.Model(&APIKey{}).Where("id = ?", key.ID).Update("tenant_external_id", key.TenantExternalID).Error; err != nil {
			t.Fatal(err)
		}
		store.CreateResource("quota-policies", AdminResource{ID: "default-" + key.TenantExternalID, Status: StatusActive,
			Fields: map[string]any{"scope": "user", "scope_id": allUsersQuotaScopeID, "tenant_external_id": key.TenantExternalID, "daily_tokens": 10}})
	}
	call, err := store.StartCall(context.Background(), project, keyA, "user-quota-model", 0)
	if err != nil || !call.UserQuotaEnabled {
		t.Fatalf("tenant default user quota was not admitted: %+v, %v", call, err)
	}
	setQuotaTimezone(t, store, "UTC")
	store.FinishCall(call, RouteSelection{}, Usage{TotalTokens: 10}, http.StatusOK, "", "127.0.0.1", "semantic-merge-test")
	var bucket QuotaBucket
	if err := store.db.First(&bucket, "key_id = ? AND scope = ? AND bucket = ?", userQuotaBucketKey(keyA.OwnerUserID, "tenant-a"), "day", "2026-10-01").Error; err != nil || bucket.TotalTokens != 10 {
		t.Fatalf("settlement lost the admitted local day or tenant: %+v, %v", bucket, err)
	}
	setQuotaTimezone(t, store, "Asia/Shanghai")
	usage, supported, err := store.GetQuotaPolicyUsage("user", keyA.OwnerUserID, "tenant-a")
	if err != nil || !supported || usage.Daily.TotalTokens != 10 {
		t.Fatalf("quota reporting did not use the configured timezone and tenant: %+v, %v", usage, err)
	}
	snapshot, err := (&Server{store: store}).userQuotaSnapshotForTenant(AdminUser{ID: keyA.OwnerUserID}, "tenant-a")
	if err != nil || !snapshot.PolicyConfigured || snapshot.Limits.DailyTokens != 10 || snapshot.Usage.Daily.TotalTokens != 10 {
		t.Fatalf("personal quota snapshot omitted the tenant default: %+v, %v", snapshot, err)
	}
	if _, err := store.StartCall(context.Background(), project, keyA, "user-quota-model", 0); err == nil || AsHTTPError(err).Code != "quota_exceeded" {
		t.Fatalf("exhausted tenant quota did not reject another call: %v", err)
	}
	other, err := store.StartCall(context.Background(), project, keyB, "user-quota-model", 0)
	if err != nil || !other.UserQuotaEnabled || other.UserQuotaID == call.UserQuotaID {
		t.Fatalf("tenant A usage leaked into tenant B: %+v, %v", other, err)
	}
	store.FinishCall(other, RouteSelection{}, Usage{}, http.StatusOK, "", "127.0.0.1", "semantic-merge-test")
}

func TestEnterpriseImageJobAliasesRemainPrivateToTheManagedPrincipal(t *testing.T) {
	store, app, created := newGatewayModelAccessKeyRebindFixture(t)
	addRebindJobModel(t, store, openAIImageModelName, ProviderOpenAI)
	job, err := store.CreateImageJob(ImageJob{ProjectID: created.Data.ProjectID, APIKeyID: created.Data.ID, Model: openAIImageModelName}, "private prompt")
	if err != nil {
		t.Fatal(err)
	}
	alias := createGatewayModelAccessKeyForTest(t, app, "same-user-image-alias", "user", "user_01")
	if response := doJSON(t, app, http.MethodGet, "/v1/image-jobs/"+job.ID, nil, alias.APIKey); response.Code != http.StatusOK {
		t.Fatalf("same-principal alias lost project access: %d %s", response.Code, response.Body)
	}
	applyGatewayIntegrationEventForTest(t, app, gatewayIntegrationEvent("evt_image_other_member", "tenant_member.added", "tenant_member", "membership_02", "tenant_01", 1, map[string]interface{}{
		"externalId": "membership_02", "principalExternalId": "user_02", "name": "Other User", "email": "other@example.test",
	}))
	response := doJSON(t, app, http.MethodPost, "/api/internal/model-access-keys", map[string]interface{}{
		"request_id": "other-user-image-key", "tenant_id": "tenant_01", "project_id": "project_01",
		"principal_type": "user", "principal_id": "user_02", "name": "Other user", "requested_by": "user_02",
	}, "integration_token")
	if response.Code != http.StatusCreated {
		t.Fatalf("create other principal key: %d %s", response.Code, response.Body)
	}
	var other gatewayModelAccessKeyCreateResponse
	if err := json.Unmarshal([]byte(response.Body), &other); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ValidateAPIKey(other.APIKey, ""); err != nil {
		t.Fatalf("other principal key must be valid before checking job privacy: %v", err)
	}
	if response := doJSON(t, app, http.MethodGet, "/v1/image-jobs/"+job.ID, nil, other.APIKey); response.Code != http.StatusNotFound {
		t.Fatalf("another managed principal read a private image job: %d %s", response.Code, response.Body)
	}
}
