package server

import (
	"fmt"
	"time"
)

const maxSafeTokenLimit int64 = 9_007_199_254_740_991

type quotaTokenSource string

const (
	quotaTokenSourceUnset    quotaTokenSource = "unset"
	quotaTokenSourceGroup    quotaTokenSource = "group"
	quotaTokenSourcePersonal quotaTokenSource = "personal"
)

type userQuotaTokenTemplate struct {
	DailyTokens  *int64
	WeeklyTokens *int64
}

type userQuotaTokenOverride struct {
	Limit     int64      `json:"limit"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type userQuotaTokenOverrides struct {
	DailyTokens  *userQuotaTokenOverride
	WeeklyTokens *userQuotaTokenOverride
}

type resolvedQuotaTokenField struct {
	Limit     *int64
	Source    quotaTokenSource
	ExpiresAt *time.Time
}

type resolvedUserQuotaTokenLimits struct {
	DailyTokens  resolvedQuotaTokenField
	WeeklyTokens resolvedQuotaTokenField
}

func resolveUserQuotaTokenLimits(at time.Time, template userQuotaTokenTemplate, overrides userQuotaTokenOverrides) (resolvedUserQuotaTokenLimits, error) {
	daily, err := resolveQuotaTokenField(at, template.DailyTokens, overrides.DailyTokens)
	if err != nil {
		return resolvedUserQuotaTokenLimits{}, fmt.Errorf("daily tokens: %w", err)
	}
	weekly, err := resolveQuotaTokenField(at, template.WeeklyTokens, overrides.WeeklyTokens)
	if err != nil {
		return resolvedUserQuotaTokenLimits{}, fmt.Errorf("weekly tokens: %w", err)
	}
	return resolvedUserQuotaTokenLimits{DailyTokens: daily, WeeklyTokens: weekly}, nil
}

func resolveQuotaTokenField(at time.Time, groupLimit *int64, personal *userQuotaTokenOverride) (resolvedQuotaTokenField, error) {
	if err := validateQuotaTokenLimit(groupLimit); err != nil {
		return resolvedQuotaTokenField{}, fmt.Errorf("invalid group template: %w", err)
	}
	if personal != nil {
		if err := validateQuotaTokenLimit(&personal.Limit); err != nil {
			return resolvedQuotaTokenField{}, fmt.Errorf("invalid personal override: %w", err)
		}
		if personal.ExpiresAt == nil || at.Before(*personal.ExpiresAt) {
			limit := personal.Limit
			result := resolvedQuotaTokenField{Limit: &limit, Source: quotaTokenSourcePersonal}
			if personal.ExpiresAt != nil {
				expiresAt := *personal.ExpiresAt
				result.ExpiresAt = &expiresAt
			}
			return result, nil
		}
	}
	if groupLimit == nil {
		return resolvedQuotaTokenField{Source: quotaTokenSourceUnset}, nil
	}
	limit := *groupLimit
	return resolvedQuotaTokenField{Limit: &limit, Source: quotaTokenSourceGroup}, nil
}

func validateQuotaTokenLimit(limit *int64) error {
	if limit != nil && (*limit <= 0 || *limit > maxSafeTokenLimit) {
		return fmt.Errorf("quota token limit must be between 1 and %d", maxSafeTokenLimit)
	}
	return nil
}
