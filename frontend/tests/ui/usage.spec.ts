import type { UserQuotaSnapshot } from "../../features/admin/core/quota-types";
import { test, expect, capture } from "./harness";
import { user } from "./fixtures/shell";
import { installUsageFixtures } from "./fixtures/global-usage";
import type { MockAPI } from "./network";

function setupUsage(api: MockAPI) {
  installUsageFixtures(api);
  const counter = { requests: 0, prompt_tokens: 0, completion_tokens: 0, total_tokens: 0, cost_usd: 0 };
  const quota: UserQuotaSnapshot = {
    user_id: user.id,
    tenant_id: "tenant-a",
    policy_configured: true,
    limits: {
      rate_limit_rpm: 20, token_limit_tpm: 800, daily_requests: 100, monthly_requests: 1000,
      daily_tokens: 800, monthly_tokens: 8000, daily_cost_usd: 10, monthly_cost_usd: 100, max_concurrency: 3,
    },
    usage: {
      minute: { ...counter, requests: 2, total_tokens: 200 },
      daily: { ...counter, requests: 25, total_tokens: 400, cost_usd: 2.5 },
      monthly: { ...counter, requests: 100, total_tokens: 2000, cost_usd: 12.5 },
    },
  };

  api.replaceResponse("GET", "/api/admin/usage/quota/tenants", { data: [{ id: "tenant-a", name: "Tenant A" }, { id: "tenant-b", name: "Tenant B" }] });
  api.replaceHandler("GET", "/api/admin/usage/quota", request => {
    const tenantID = request.query.get("tenant_id");
    return {
      json: tenantID === "tenant-b"
        ? { ...quota, tenant_id: tenantID, limits: { ...quota.limits, rate_limit_rpm: 40 }, usage: { ...quota.usage, daily: { ...quota.usage.daily, total_tokens: 600 } } }
        : quota,
    };
  }, query => {
    const tenantID = query.get("tenant_id");
    if (tenantID !== "tenant-a" && tenantID !== "tenant-b") throw new Error(`unexpected quota tenant ${tenantID}`);
  });
}

test("usage current-user quota is visible to the signed-in administrator", async ({ page, api }, testInfo) => {
  setupUsage(api);
  await page.goto("/usage");

  const quota = page.locator("section.personal-quota-report");
  await expect(quota.getByRole("heading", { name: "当前用户配额" })).toBeVisible();
  await expect(quota.getByText("已配置用户聚合策略")).toBeVisible();
  await expect(quota.getByText("本分钟 Token")).toBeVisible();
  await expect(quota.getByText("本月成本")).toBeVisible();
  await expect(quota.getByText("RPM 20")).toBeVisible();
  await expect(quota.getByText("TPM 800")).toBeVisible();
  await expect(quota.getByText("最大并发 3")).toBeVisible();
  expect(api.calls.filter(call => call.path === "/api/admin/usage/quota")).toHaveLength(1);
  const tenantSelector = quota.getByRole("combobox", { name: "当前租户" });
  await expect(tenantSelector).toHaveValue("tenant-a");
  await tenantSelector.selectOption("tenant-b");
  await expect(quota.getByText("RPM 40")).toBeVisible();
  const quotaCalls = api.calls.filter(call => call.path === "/api/admin/usage/quota");
  expect(quotaCalls).toHaveLength(2);
  expect(quotaCalls[1].query.get("tenant_id")).toBe("tenant-b");
  await capture(page, testInfo, quota, "usage-current-user-quota", "用量统计：当前用户配额");
});
