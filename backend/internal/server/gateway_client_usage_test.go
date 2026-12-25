package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestGatewayClientUsage(t *testing.T) {
	store := NewMemoryStore()
	for _, entity := range []any{
		&GatewayTenant{ID: "local", ExternalTenantID: "tenant"},
		&GatewayProject{ID: "project", TenantID: "local", Name: "Atlas", ExternalProjectID: "p1", OrganizationID: "org"},
		&GatewayOrganization{ID: "org", TenantID: "local", Name: "Engineering", ExternalOrganizationID: "o1"},
		&GatewayProject{ID: "foreign", TenantID: "other", Name: "Foreign", ExternalProjectID: "p2"},
	} {
		if err := store.db.Create(entity).Error; err != nil {
			t.Fatal(err)
		}
	}
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	now := time.Date(2026, 12, 23, 17, 0, 0, 0, time.UTC)
	for _, key := range []APIKey{
		{ID: "k1", TenantExternalID: "tenant", PrincipalType: "user", PrincipalExternalID: "a"},
		{ID: "k2", TenantExternalID: "tenant", PrincipalType: "user", PrincipalExternalID: "ab"},
		{ID: "k3", TenantExternalID: "other", PrincipalType: "user", PrincipalExternalID: "a"},
		{ID: "k4", TenantExternalID: "tenant", PrincipalType: "workload", PrincipalExternalID: "a"},
	} {
		key.ManagedBy = gatewayModelAccessKeyManagedBy
		key.KeyHash = key.ID
		if err := store.db.Create(&key).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []RequestLog{
		{ID: "r1", APIKeyID: "k1", UserAgent: "AcmeAI/2.7.1 (Linux)", StatusCode: 200},
		{ID: "r2", APIKeyID: "k1", UserAgent: "AcmeAI/2.8.0", StatusCode: 429},
		{ID: "r3", APIKeyID: "k2", UserAgent: "openai-python/1.60.0", StatusCode: 200},
		{ID: "r4", APIKeyID: "k3", UserAgent: "Foreign/1", StatusCode: 200},
		{ID: "r5", APIKeyID: "k4", StatusCode: 200},
	} {
		row.RequestID = row.ID
		row.ProjectID = "project"
		if row.ID == "r3" {
			row.ProjectID = "foreign"
		}
		row.CreatedAt = now
		row.ModelName = "model"
		if err := store.db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"u1", "u2"} {
		if err := store.db.Create(&UsageRecord{ID: id, RequestID: "r1", APIKeyID: "k1", CreatedAt: now, TotalTokens: 13}).Error; err != nil {
			t.Fatal(err)
		}
	}
	path := "/api/internal/client-usage?tenant_id=tenant&date_from=2026-12-24&date_to=2026-12-24"
	if got := doJSON(t, app, http.MethodGet, path, nil, ""); got.Code == http.StatusOK {
		t.Fatal("missing integration authentication")
	}
	for _, tc := range []struct {
		suffix string
		count  int
	}{{"&user_id=a&attribution=1", 1}, {"", 3}, {"&attribution=1", 3}} {
		got := doJSON(t, app, http.MethodGet, path+tc.suffix, nil, "integration_token")
		var body struct {
			Data []GatewayClientUsage `json:"data"`
		}
		if got.Code != 200 || json.Unmarshal([]byte(got.Body), &body) != nil || len(body.Data) != tc.count {
			t.Fatalf("bad usage: %d %s", got.Code, got.Body)
		}
		found := false
		for _, item := range body.Data {
			if tc.suffix != "&attribution=1" || item.UserID == "ab" {
				if item.ProjectID != "" || item.Organization != "" || item.Project != "" {
					t.Fatalf("unexpected attribution: %+v", item)
				}
			} else if item.Project != "Atlas" || item.Organization != "Engineering" || item.ProjectID != "p1" || item.OrganizationID != "o1" {
				t.Fatalf("missing attribution: %+v", item)
			}
			if item.Client == "AcmeAI" {
				if len(item.Versions) != 2 || item.Versions[0] != "2.7.1" || item.Versions[1] != "2.8.0" {
					t.Fatalf("bad versions: %+v", item)
				}
				found = true
				if item.Requests != 2 || item.Errors != 1 || item.Tokens != 26 || item.UserID != "a" || item.Date != "2026-12-24" {
					t.Fatalf("bad aggregation: %+v", item)
				}
			}
		}
		if !found {
			t.Fatal("missing AcmeAI")
		}
	}
}

func TestGatewayVersionSamples(t *testing.T) {
	var versions []string
	for _, agent := range []string{"App/1.1.1 (Linux)", "App/1.1.1", "App/1.0-private", "App/2.0.0/extra", "App/9.0", "App/3.2", "App/0.8", "App/222222222222222222222222222222.1"} {
		versions = addClientVersion(versions, agent)
	}
	if len(versions) != 3 || versions[0] != "0.8" || versions[1] != "1.1.1" || versions[2] != "3.2" {
		t.Fatalf("unexpected samples: %v", versions)
	}
}

func TestGatewayClientName(t *testing.T) {
	for ua, want := range map[string]string{"AcmeAI/2.7.1": "AcmeAI", "openai-python/1.60.0": "openai-python", "dev-proxy/1.0-beta (unknown)": "dev-proxy", "": "", "codex_cli_rs/0.91.0": "Codex CLI", "claude-cli/1.0 (external, cli)": "Claude Code", "Lumen/1.0 (Windows)": "Lumen"} {
		if got, _ := gatewayClientName(ua); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
