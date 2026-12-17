package server

import "net/http"

func imageJobErrorStatus(code string) int {
	switch code {
	case "codex_image_forbidden", "model_not_allowed":
		return http.StatusForbidden
	case "codex_image_account_unavailable", "image_provider_unavailable", "provider_unavailable":
		return http.StatusServiceUnavailable
	case "codex_account_auth_failed", "image_authorization_lost":
		return http.StatusUnauthorized
	case "codex_rate_limited", "codex_quota_exhausted":
		return http.StatusTooManyRequests
	case "image_generation_timeout":
		return http.StatusGatewayTimeout
	case "missing_prompt", "invalid_input_image", "image_mask_not_supported":
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}
