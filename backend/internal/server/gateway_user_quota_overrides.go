package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

type GatewayUserQuotaOverride struct {
	TenantID     string                  `json:"tenant_id" gorm:"primaryKey;column:tenant_external_id"`
	PrincipalID  string                  `json:"principal_id" gorm:"primaryKey;column:external_principal_id"`
	Revision     int64                   `json:"revision"`
	RequestID    string                  `json:"request_id"`
	RequestedBy  string                  `json:"requested_by"`
	Reason       string                  `json:"reason"`
	DailyTokens  *userQuotaTokenOverride `json:"daily_tokens" gorm:"serializer:json"`
	WeeklyTokens *userQuotaTokenOverride `json:"weekly_tokens" gorm:"serializer:json"`
	UpdatedAt    time.Time               `json:"updated_at" gorm:"autoUpdateTime:false"`
}

type GatewayUserQuotaOverrideInput struct {
	TenantID     string          `json:"tenant_id"`
	PrincipalID  string          `json:"principal_id"`
	Revision     int64           `json:"revision"`
	RequestID    string          `json:"request_id"`
	RequestedBy  string          `json:"requested_by"`
	Reason       string          `json:"reason"`
	DailyTokens  json.RawMessage `json:"daily_tokens"`
	WeeklyTokens json.RawMessage `json:"weekly_tokens"`
}

type GatewayUserQuotaOverrideResult struct {
	Outcome string                   `json:"outcome"`
	Data    GatewayUserQuotaOverride `json:"data"`
}

func (s *Server) handleGatewayUserQuotaOverrides(w http.ResponseWriter, r *http.Request) {
	if !s.requireGatewayIntegrationToken(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, r, NewHTTPError(http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed"))
		return
	}
	var raw json.RawMessage
	if err := s.decodeJSON(w, r, &raw); err != nil {
		writeError(w, r, err)
		return
	}
	var input GatewayUserQuotaOverrideInput
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeError(w, r, invalidGatewayUserQuotaOverride())
		return
	}
	if !s.requireGatewayIntegrationTenant(w, r, input.TenantID) {
		return
	}
	result, err := s.store.ApplyGatewayUserQuotaOverride(input)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleGatewayUserQuotaOverrideItem(w http.ResponseWriter, r *http.Request) {
	if !s.requireGatewayIntegrationToken(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, r, NewHTTPError(http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed"))
		return
	}
	tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	if !s.requireGatewayIntegrationTenant(w, r, tenantID) {
		return
	}
	const principalPathPrefix = "/api/internal/user-quota-overrides/"
	escapedPrincipalID := strings.TrimPrefix(r.URL.EscapedPath(), principalPathPrefix)
  if escapedPrincipalID == "" {
		writeError(w, r, invalidGatewayUserQuotaOverride())
		return
	}
	principalID, err := url.PathUnescape(escapedPrincipalID)
	if err != nil {
		writeError(w, r, invalidGatewayUserQuotaOverride())
		return
	}
	principalID = strings.TrimSpace(principalID)
	if principalID == "" || len(principalID) > 200 {
		writeError(w, r, invalidGatewayUserQuotaOverride())
		return
	}
	result, err := s.store.GetGatewayUserQuotaOverride(tenantID, principalID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": result})
}

func normalizeGatewayUserQuotaOverride(input GatewayUserQuotaOverrideInput) (GatewayUserQuotaOverride, error) {
	command := GatewayUserQuotaOverride{
		TenantID: strings.TrimSpace(input.TenantID), PrincipalID: strings.TrimSpace(input.PrincipalID),
		RequestID: strings.TrimSpace(input.RequestID), RequestedBy: strings.TrimSpace(input.RequestedBy),
		Revision: input.Revision, Reason: strings.TrimSpace(input.Reason),
	}
	for _, identity := range []string{command.TenantID, command.PrincipalID, command.RequestID, command.RequestedBy} {
		if identity == "" || len(identity) > 200 {
			return GatewayUserQuotaOverride{}, invalidGatewayUserQuotaOverride()
		}
	}
	if command.Revision <= 0 || command.Revision > maxSafeTokenLimit || command.Reason == "" || utf8.RuneCountInString(command.Reason) > 500 {
		return GatewayUserQuotaOverride{}, invalidGatewayUserQuotaOverride()
	}
	if command.RequestedBy == command.PrincipalID {
		return GatewayUserQuotaOverride{}, NewHTTPError(http.StatusForbidden, "user_quota_override_self_change", "Administrators cannot modify their own quota")
	}
	var err error
	command.DailyTokens, err = parseGatewayUserQuotaOverrideField(input.DailyTokens)
	if err != nil {
		return GatewayUserQuotaOverride{}, err
	}
	command.WeeklyTokens, err = parseGatewayUserQuotaOverrideField(input.WeeklyTokens)
	return command, err
}

func parseGatewayUserQuotaOverrideField(raw json.RawMessage) (*userQuotaTokenOverride, error) {
	if len(raw) == 0 {
		return nil, invalidGatewayUserQuotaOverride()
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var field userQuotaTokenOverride
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&field); err != nil {
		return nil, invalidGatewayUserQuotaOverride()
	}
	if err := validateQuotaTokenLimit(&field.Limit); err != nil {
		return nil, invalidGatewayUserQuotaOverride()
	}
	if field.ExpiresAt != nil {
		expiresAt := field.ExpiresAt.UTC()
		field.ExpiresAt = &expiresAt
	}
	return &field, nil
}

func invalidGatewayUserQuotaOverride() error {
	return NewHTTPError(http.StatusBadRequest, "invalid_user_quota_override", "A complete versioned quota snapshot and adjustment reason are required")
}
