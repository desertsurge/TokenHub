package server

import (
	"net/http"
	"strings"
	"time"
)

// asyncJobUserQuotaScope preserves the bucket reserved at admission. An absent
// snapshot has unknown scope and must be inferred before refunding an admitted
// user-quota job. Reporting attribution must not move a shared historical bucket.
func asyncJobUserQuotaScope(bucketID, userID, tenantExternalID string) (string, string) {
	bucketID = strings.TrimSpace(bucketID)
	legacyID := userQuotaBucketKey(userID)
	if bucketID == "" {
		bucketID = legacyID
	}
	if bucketID == legacyID {
		return bucketID, ""
	}
	return bucketID, strings.TrimSpace(tenantExternalID)
}

func quotaActualTokens(call CallContext, usage Usage) int64 {
	providerTokens := meteredTokens(usage)
	actualTokens := usage.RateLimitTokens
	if actualTokens <= 0 {
		actualTokens = providerTokens
	}
	if call.StreamOutputCommitted && providerTokens == 0 && actualTokens < call.ReservedTokens {
		actualTokens = call.ReservedTokens
	}
	if retrievalTokenQuantityUnknown(usage) && actualTokens < call.ReservedTokens {
		actualTokens = call.ReservedTokens
	}
	return actualTokens
}

func modelGroupQuotaUsageIsUnknown(call CallContext, usage Usage, statusCode int) bool {
	if call.modelGroupQuotaUsageUnknown {
		return true
	}
	if quotaActualTokens(call, usage) == 0 {
		if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
			return true
		}
		if statusCode >= http.StatusBadRequest {
			for _, attempt := range call.RouteAttempts {
				if attempt.Invoked {
					return true
				}
			}
		}
	}
	return false
}

// Transcription period quotas count available provider token evidence without
// changing recorded totals or counting rate-limit estimates and reservations.
func apiKeyPeriodUsage(call CallContext, usage Usage) Usage {
	if audioTranscriptionEndpoint([]string{call.RouteProtocol}) {
		usage.TotalTokens = meteredTokens(usage)
	}
	return usage
}

func imageJobAdmissionCall(job ImageJob) CallContext {
	startedAt := time.Time{}
	if job.AdmittedAt != nil {
		startedAt = *job.AdmittedAt
	}
	userQuotaID, _ := asyncJobUserQuotaScope(job.UserQuotaID, job.AttributedUserID, job.TenantExternalID)
	return CallContext{
		RequestID:             job.RequestID,
		Key:                   APIKey{ID: job.APIKeyID, TenantExternalID: job.TenantExternalID},
		StartedAt:             startedAt,
		TokenLimitBucket:      job.TokenLimitBucket,
		MinuteRequestHeld:     job.MinuteRequestHeld,
		ReservedTokens:        job.ReservedTokens,
		UserQuotaID:           userQuotaID,
		UserQuotaEnabled:      job.UserQuotaEnabled,
		UserMinuteRequestHeld: job.UserMinuteRequestHeld,
		UserTokenLimitBucket:  job.UserTokenLimitBucket,
		AttributedUserID:      job.AttributedUserID,
		RedisBillingAdmitted:  job.RedisBillingAdmitted,
		RedisKeyLeaseHeld:     job.RedisKeyLeaseHeld,
		RedisUserLeaseHeld:    job.RedisUserLeaseHeld,
	}
}
