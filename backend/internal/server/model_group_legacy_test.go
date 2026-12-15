package server

import "testing"

func TestModelGroupLegacyKeyRequiresTrustedOwner(t *testing.T) {
	store := NewMemoryStore()
	key := APIKey{ManagedBy: gatewayModelAccessKeyManagedBy, PrincipalType: "user", PrincipalExternalID: "legacy", OwnerUserID: "owner"}
	if _, err := gatewayModelGroupForUser(store.db, key); err == nil {
		t.Fatal("unknown legacy identity was accepted")
	}
	if err := store.db.Create(&GatewayManagedUser{ExternalPrincipalID: "legacy", AdminUserID: "owner"}).Error; err != nil {
		t.Fatal(err)
	}
	if group, err := gatewayModelGroupForUser(store.db, key); err != nil || group != nil {
		t.Fatalf("legacy identity: group=%v error=%v", group, err)
	}
	key.OwnerUserID = "other"
	if _, err := gatewayModelGroupForUser(store.db, key); err == nil {
		t.Fatal("untrusted owner was accepted")
	}
	key.OwnerUserID = "owner"
	if err := store.db.Create(&GatewayTenant{ID: "t1", ExternalTenantID: "tenant", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&GatewayPrincipal{ID: "p1", TenantID: "t1", ExternalPrincipalID: "legacy", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Table("gateway_tenants").Where("id = ?", "t1").Update("model_group_enforcement_enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := gatewayModelGroupForUser(store.db, key); err == nil {
		t.Fatal("unscoped legacy key bypassed enforcement")
	}
}
