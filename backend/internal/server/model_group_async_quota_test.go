package server

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func newModelGroupAsyncQuotaScope(t *testing.T) (*GormStore, Project, APIKey) {
	t.Helper()
	store := NewMemoryStore()
	t.Cleanup(func() { _ = store.Close() })
	server := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"})
	t.Cleanup(func() { _ = server.Shutdown(context.Background()) })
	app := server.Handler()
	seedGatewayModelAccessKeyScope(t, app)
	store.AddModel(Model{ID: "async-quota-model", Name: "async-quota-model", Status: StatusActive})
	store.AddModel(Model{ID: "async-quota-image-model", Name: openAIImageModelName, Status: StatusActive})
	if err := store.db.Create(&AdminResource{ID: "async-quota-group", Kind: "teams", Status: StatusActive, Fields: map[string]any{
		"resource_type": gatewayModelGroupResourceType, "managed_by": "lumen_model_group",
		"tenant_id": "tenant_01", "external_group_id": "async-quota", "policy_revision": int64(1),
		"model_access_mode": "restricted", "models": []string{"async-quota-model", "async-quota-image-model"}, "is_default": true,
		"quota_template": map[string]any{"daily_tokens": int64(100), "weekly_tokens": int64(500)},
	}}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyGatewayModelGroupAssignment(GatewayModelGroupAssignmentCommand{
		RequestID: "async-quota-assignment", TenantID: "tenant_01", PrincipalID: "user_01", RelationRevision: 1,
		ResolutionStatus: "resolved", GroupExternalID: "async-quota", GroupPolicyRevision: 1, ResolutionPath: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	activateModelGroupEnforcementForTest(t, app, "tenant_01")
	created := createGatewayModelAccessKeyForTest(t, app, "async-quota-key", "user", "user_01")
	project, key, err := store.ValidateAPIKey(created.APIKey, "")
	if err != nil {
		t.Fatal(err)
	}
	return store, project, key
}

func admitModelGroupQuotaResponse(t *testing.T, store *GormStore, project Project, key APIKey) (ResponseJob, CallContext) {
	t.Helper()
	job, err := store.CreateResponseJob(ResponseJob{
		ProjectID: project.ID, APIKeyID: key.ID, AttributedUserID: usageAttributionUserID(key, project), Model: "async-quota-model",
	}, []byte(`{"request":{"model":"async-quota-model","input":"quota","background":true}}`))
	if err != nil {
		t.Fatal(err)
	}
	claimed, retained, err := store.ClaimResponseJob("quota-worker", time.Minute, time.Minute)
	if err != nil || !retained || claimed.ID != job.ID {
		t.Fatalf("claim response: retained=%v err=%v", retained, err)
	}
	call, retained, err := store.AdmitResponseJob(context.Background(), job.ID, "quota-worker", claimed.LeaseEpoch, key, job.Model, 80)
	if err != nil || !retained {
		t.Fatalf("admit response: retained=%v err=%v", retained, err)
	}
	t.Cleanup(func() { store.ReleaseResponseJobAdmission(call.RequestID) })
	return claimed, call
}

func assertModelGroupAsyncQuota(t *testing.T, store *GormStore, requestID, status string, tokens int64) {
	t.Helper()
	var admission modelGroupQuotaAdmission
	if err := store.db.First(&admission, "request_id = ?", requestID).Error; err != nil {
		t.Fatal(err)
	}
	if admission.Status != status || admission.ActualTokens != tokens {
		t.Fatalf("quota admission = %+v, want status %s and tokens %d", admission, status, tokens)
	}
	for _, period := range []struct{ scope, bucket string }{{modelGroupQuotaDayScope, admission.DayBucket}, {modelGroupQuotaWeekScope, admission.WeekBucket}} {
		var counter QuotaBucket
		if err := store.db.First(&counter, "key_id = ? AND scope = ? AND bucket = ?", admission.UserQuotaID, period.scope, period.bucket).Error; err != nil {
			t.Fatal(err)
		}
		if counter.TotalTokens != tokens {
			t.Fatalf("%s tokens = %d, want %d", period.scope, counter.TotalTokens, tokens)
		}
	}
}

func TestModelGroupResponseQuotaRecoveryAndShutdown(t *testing.T) {
	for _, action := range []string{"shutdown", "recovery", "cancel-recovery", "dispatched-recovery", "dispatched-shutdown"} {
		t.Run(action, func(t *testing.T) {
			store, project, key := newModelGroupAsyncQuotaScope(t)
			job, call := admitModelGroupQuotaResponse(t, store, project, key)
			dispatched := action == "dispatched-recovery" || action == "dispatched-shutdown"
			if dispatched {
				if retained, err := store.MarkResponseJobPhase(job.ID, "quota-worker", job.LeaseEpoch, responseJobPhaseDispatched, call.RequestID); err != nil || !retained {
					t.Fatalf("dispatch: retained=%v err=%v", retained, err)
				}
			}
			if action == "cancel-recovery" {
				if _, retained, err := store.CancelResponseJob(job.ID, "quota-user", time.Minute); err != nil || !retained {
					t.Fatalf("cancel: retained=%v err=%v", retained, err)
				}
			}
			for range 2 {
				if action == "shutdown" || action == "dispatched-shutdown" {
					if _, _, err := store.ShutdownResponseJob(job.ID, "quota-worker", job.LeaseEpoch, time.Minute); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := store.db.Model(&ResponseJob{}).Where("id = ?", job.ID).Update("lease_expires_at", time.Now().UTC().Add(-time.Minute)).Error; err != nil {
						t.Fatal(err)
					}
					if _, _, _, err := store.RecoverResponseJobs(time.Minute); err != nil {
						t.Fatal(err)
					}
				}
			}
			if dispatched {
				assertModelGroupAsyncQuota(t, store, call.RequestID, "recovered", 80)
			} else {
				assertModelGroupAsyncQuota(t, store, call.RequestID, "settled", 0)
			}
		})
	}
}

func TestModelGroupResponseQuotaFinalization(t *testing.T) {
	for _, scenario := range []string{"completed", "completed-unknown-usage", "timeout", "before-dispatch", "key-deleted"} {
		t.Run(scenario, func(t *testing.T) {
			store, project, key := newModelGroupAsyncQuotaScope(t)
			job, call := admitModelGroupQuotaResponse(t, store, project, key)
			if scenario != "before-dispatch" {
				if retained, err := store.MarkResponseJobPhase(job.ID, "quota-worker", job.LeaseEpoch, responseJobPhaseDispatched, call.RequestID); err != nil || !retained {
					t.Fatalf("dispatch: retained=%v err=%v", retained, err)
				}
			}
			status, statusCode, errorCode, usage := responseJobStatusSucceeded, http.StatusOK, "", Usage{TotalTokens: 25}
			if scenario == "completed-unknown-usage" {
				usage = Usage{}
				call.RouteAttempts = []RouteAttempt{{Invoked: true, Status: http.StatusOK}}
			}
			if scenario == "timeout" || scenario == "before-dispatch" {
				status, statusCode, errorCode, usage = responseJobStatusFailed, http.StatusGatewayTimeout, "response_job_timeout", Usage{}
			}
			if scenario == "key-deleted" {
				if err := store.db.Delete(&APIKey{}, "id = ?", key.ID).Error; err != nil {
					t.Fatal(err)
				}
			}
			if _, retained, err := store.FinalizeResponseJob(call, job.ID, "quota-worker", job.LeaseEpoch, status, nil, RouteSelection{}, usage, statusCode, errorCode, "", "", "", time.Minute); err != nil || !retained {
				t.Fatalf("finalize: retained=%v err=%v", retained, err)
			}
			wantStatus, wantTokens := "settled", int64(25)
			if scenario == "completed-unknown-usage" || scenario == "timeout" {
				wantStatus, wantTokens = "recovered", 80
			} else if scenario == "before-dispatch" {
				wantTokens = 0
			}
			assertModelGroupAsyncQuota(t, store, call.RequestID, wantStatus, wantTokens)
		})
	}
}

func TestModelGroupImageQuotaRestartRecovery(t *testing.T) {
	for _, status := range []string{imageJobStatusQueued, imageJobStatusRunning} {
		t.Run(status, func(t *testing.T) {
			store, project, key := newModelGroupAsyncQuotaScope(t)
			job, call, err := store.CreateImageJobWithAdmission(context.Background(), project, key, "async-quota-model", 80, ImageJob{Model: "async-quota-model"}, "quota")
			if err != nil {
				t.Fatal(err)
			}
			if status == imageJobStatusRunning {
				if _, retained, err := store.ClaimImageJob(job.ID); err != nil || !retained {
					t.Fatalf("claim image: retained=%v err=%v", retained, err)
				}
			}
			for range 2 {
				if _, err := store.FailUnfinishedImageJobs("image_worker_restarted", "restart"); err != nil {
					t.Fatal(err)
				}
			}
			if status == imageJobStatusRunning {
				assertModelGroupAsyncQuota(t, store, call.RequestID, "recovered", 80)
			} else {
				assertModelGroupAsyncQuota(t, store, call.RequestID, "settled", 0)
			}
		})
	}
}

func TestModelGroupImageQuotaFinalization(t *testing.T) {
	for _, scenario := range []string{"completed", "timeout", "before-dispatch", "authorization-lost"} {
		t.Run(scenario, func(t *testing.T) {
			store, project, key := newModelGroupAsyncQuotaScope(t)
			server := NewWithConfig(store, Config{SecretKey: "test_secret", ImageStorageDir: t.TempDir()})
			t.Cleanup(func() { _ = server.Shutdown(context.Background()) })
			provider := store.AddProvider(Provider{ID: "async-image-provider", Name: "Async Image Provider", Type: ProviderOpenAI, Status: StatusActive, Healthy: true})
			store.AddRoute(ModelRoute{ID: "async-image-route", ModelName: openAIImageModelName, ProviderID: provider.ID, ProviderModel: openAIImageModelName, Status: StatusActive, Priority: 1, Weight: 100})
			job, call, err := store.CreateImageJobWithAdmission(context.Background(), project, key, openAIImageModelName, 80, ImageJob{Model: openAIImageModelName, Action: "generate"}, "quota")
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "before-dispatch" {
				if err := store.db.Model(&ModelRoute{}).Where("id = ?", "async-image-route").Update("status", StatusDisabled).Error; err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "authorization-lost" {
				if err := store.db.Model(&APIKey{}).Where("id = ?", key.ID).Update("status", StatusDisabled).Error; err != nil {
					t.Fatal(err)
				}
			}
			invoked := false
			server.imageRunner = func(context.Context, RouteSelection, ImageJob) ([]byte, string, Usage, error) {
				invoked = true
				if scenario == "timeout" {
					return nil, "", Usage{}, context.DeadlineExceeded
				}
				return realPNGFixture(t), "", Usage{TotalTokens: 25}, nil
			}
			server.processImageJob(imageJobWork{job: job, call: call})
			wantStatus, wantTokens := "settled", int64(25)
			if scenario == "timeout" {
				wantStatus, wantTokens = "recovered", 80
			} else if scenario == "before-dispatch" || scenario == "authorization-lost" {
				wantTokens = 0
				if invoked {
					t.Fatal("rejected image reached the provider")
				}
			}
			assertModelGroupAsyncQuota(t, store, call.RequestID, wantStatus, wantTokens)
		})
	}
}

func TestModelGroupImageDuplicateWorkCannotRefundRunningReservation(t *testing.T) {
	store, project, key := newModelGroupAsyncQuotaScope(t)
	server := NewWithConfig(store, Config{SecretKey: "test_secret", ImageStorageDir: t.TempDir()})
	t.Cleanup(func() { _ = server.Shutdown(context.Background()) })
	job, call, err := store.CreateImageJobWithAdmission(context.Background(), project, key, "async-quota-model", 80, ImageJob{Model: "async-quota-model"}, "quota")
	if err != nil {
		t.Fatal(err)
	}
	if _, retained, err := store.ClaimImageJob(job.ID); err != nil || !retained {
		t.Fatalf("claim image: retained=%v err=%v", retained, err)
	}
	server.processImageJob(imageJobWork{job: job, call: call})
	var admission modelGroupQuotaAdmission
	if err := store.db.First(&admission, "request_id = ?", call.RequestID).Error; err != nil {
		t.Fatal(err)
	}
	if admission.Status != "reserved" {
		t.Fatalf("duplicate work changed a running reservation: %+v", admission)
	}
	if logs := store.ListRequestLogs(); len(logs) != 0 {
		t.Fatalf("duplicate work finalized the active call: %+v", logs)
	}
}

func TestModelGroupSyncUnknownUsageAfterInvocationRetainsReservation(t *testing.T) {
	for _, invoked := range []bool{false, true} {
		t.Run(map[bool]string{false: "before-invocation", true: "after-invocation"}[invoked], func(t *testing.T) {
			store, project, key := newModelGroupAsyncQuotaScope(t)
			call, err := store.StartCall(context.Background(), project, key, "async-quota-model", 80)
			if err != nil {
				t.Fatal(err)
			}
			if invoked {
				call.RouteAttempts = []RouteAttempt{{Invoked: true}}
			}
			store.FinishCall(call, RouteSelection{}, Usage{}, http.StatusGatewayTimeout, "provider_timeout", "", "")
			wantStatus, wantTokens := "settled", int64(0)
			if invoked {
				wantStatus, wantTokens = "recovered", 80
			}
			assertModelGroupAsyncQuota(t, store, call.RequestID, wantStatus, wantTokens)
		})
	}
}

func TestModelGroupSyncSuccessfulUnknownUsageAfterInvocationRetainsReservation(t *testing.T) {
	store, project, key := newModelGroupAsyncQuotaScope(t)
	call, err := store.StartCall(context.Background(), project, key, "async-quota-model", 80)
	if err != nil {
		t.Fatal(err)
	}
	call.RouteAttempts = []RouteAttempt{{Invoked: true, Status: http.StatusOK}}
	store.FinishCall(call, RouteSelection{}, Usage{}, http.StatusOK, "", "", "")
	assertModelGroupAsyncQuota(t, store, call.RequestID, "recovered", 80)
}
