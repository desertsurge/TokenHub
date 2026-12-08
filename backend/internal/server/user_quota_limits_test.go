package server

import (
	"testing"
	"time"
)

func TestResolveUserQuotaTokenLimitsUsesIndependentGroupFields(t *testing.T) {
	weekly := int64(1_000_000)
	resolved, err := resolveUserQuotaTokenLimits(
		time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC),
		userQuotaTokenTemplate{WeeklyTokens: &weekly},
		userQuotaTokenOverrides{},
	)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.DailyTokens.Limit != nil || resolved.DailyTokens.Source != quotaTokenSourceUnset {
		t.Fatalf("unset daily template became a limit: %+v", resolved.DailyTokens)
	}
	if resolved.WeeklyTokens.Limit == nil || *resolved.WeeklyTokens.Limit != weekly || resolved.WeeklyTokens.Source != quotaTokenSourceGroup {
		t.Fatalf("weekly group limit was not retained: %+v", resolved.WeeklyTokens)
	}
}

func TestResolveUserQuotaTokenLimitsAllowsPersonalIncreaseWithoutReducingOtherField(t *testing.T) {
	daily := int64(200_000)
	weekly := int64(1_000_000)
	resolved, err := resolveUserQuotaTokenLimits(
		time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC),
		userQuotaTokenTemplate{DailyTokens: &daily, WeeklyTokens: &weekly},
		userQuotaTokenOverrides{WeeklyTokens: &userQuotaTokenOverride{Limit: 1_500_000}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.DailyTokens.Limit == nil || *resolved.DailyTokens.Limit != daily || resolved.DailyTokens.Source != quotaTokenSourceGroup {
		t.Fatalf("unmodified daily limit changed: %+v", resolved.DailyTokens)
	}
	if resolved.WeeklyTokens.Limit == nil || *resolved.WeeklyTokens.Limit != 1_500_000 || resolved.WeeklyTokens.Source != quotaTokenSourcePersonal {
		t.Fatalf("personal weekly increase was reduced to group limit: %+v", resolved.WeeklyTokens)
	}
}

func TestResolveUserQuotaTokenLimitsExpiresAtExactInstant(t *testing.T) {
	expiresAt := time.Date(2026, 12, 8, 16, 0, 0, 0, time.UTC)
	daily := int64(100_000)
	overrides := userQuotaTokenOverrides{DailyTokens: &userQuotaTokenOverride{Limit: 300_000, ExpiresAt: &expiresAt}}
	template := userQuotaTokenTemplate{DailyTokens: &daily}

	before, err := resolveUserQuotaTokenLimits(expiresAt.Add(-time.Nanosecond), template, overrides)
	if err != nil {
		t.Fatal(err)
	}
	if before.DailyTokens.Limit == nil || *before.DailyTokens.Limit != 300_000 || before.DailyTokens.Source != quotaTokenSourcePersonal || before.DailyTokens.ExpiresAt == nil || !before.DailyTokens.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("override did not remain active before expiry: %+v", before.DailyTokens)
	}
	atExpiry, err := resolveUserQuotaTokenLimits(expiresAt, template, overrides)
	if err != nil {
		t.Fatal(err)
	}
	if atExpiry.DailyTokens.Limit == nil || *atExpiry.DailyTokens.Limit != daily || atExpiry.DailyTokens.Source != quotaTokenSourceGroup || atExpiry.DailyTokens.ExpiresAt != nil {
		t.Fatalf("expired override did not fall back to group: %+v", atExpiry.DailyTokens)
	}
}

func TestResolveUserQuotaTokenLimitsExpiresToUnsetTemplate(t *testing.T) {
	expiresAt := time.Date(2026, 12, 8, 16, 0, 0, 0, time.UTC)
	overrides := userQuotaTokenOverrides{WeeklyTokens: &userQuotaTokenOverride{Limit: 300_000, ExpiresAt: &expiresAt}}
	before, err := resolveUserQuotaTokenLimits(expiresAt.Add(-time.Nanosecond), userQuotaTokenTemplate{}, overrides)
	if err != nil {
		t.Fatal(err)
	}
	if before.WeeklyTokens.Limit == nil || *before.WeeklyTokens.Limit != 300_000 || before.WeeklyTokens.Source != quotaTokenSourcePersonal {
		t.Fatalf("personal limit without a group template was not applied: %+v", before.WeeklyTokens)
	}
	after, err := resolveUserQuotaTokenLimits(expiresAt, userQuotaTokenTemplate{}, overrides)
	if err != nil {
		t.Fatal(err)
	}
	if after.WeeklyTokens.Limit != nil || after.WeeklyTokens.Source != quotaTokenSourceUnset || after.WeeklyTokens.ExpiresAt != nil {
		t.Fatalf("expired override did not return to an unset template: %+v", after.WeeklyTokens)
	}
}

func TestResolveUserQuotaTokenLimitsRejectsInvalidStoredLimits(t *testing.T) {
	for _, testCase := range []struct {
		name      string
		template  userQuotaTokenTemplate
		overrides userQuotaTokenOverrides
	}{
		{name: "zero-template", template: userQuotaTokenTemplate{DailyTokens: quotaTokenInt64(0)}},
		{name: "negative-template", template: userQuotaTokenTemplate{WeeklyTokens: quotaTokenInt64(-1)}},
		{name: "oversized-template", template: userQuotaTokenTemplate{WeeklyTokens: quotaTokenInt64(9_007_199_254_740_992)}},
		{name: "zero-override", overrides: userQuotaTokenOverrides{DailyTokens: &userQuotaTokenOverride{Limit: 0}}},
		{name: "oversized-override", overrides: userQuotaTokenOverrides{WeeklyTokens: &userQuotaTokenOverride{Limit: 9_007_199_254_740_992}}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := resolveUserQuotaTokenLimits(time.Now(), testCase.template, testCase.overrides); err == nil {
				t.Fatal("invalid stored quota limit must fail closed")
			}
		})
	}
}

func quotaTokenInt64(value int64) *int64 { return &value }
