// Registers the e2e server's first account, which the server makes its global administrator, before any spec.

import type { FullConfig } from "@playwright/test";
import { createApiClient } from "../sdk/mddb/ts/v1/api.gen";

// Specs read the administrator's token from ADMIN_TOKEN_ENV; Playwright passes
// the environment that global setup leaves to every worker.
export const ADMIN_TOKEN_ENV = "MDDB_E2E_ADMIN_TOKEN";

export default async function globalSetup(config: FullConfig) {
  const baseURL = config.projects[0]?.use.baseURL;
  if (!baseURL) throw new Error("Playwright config has no baseURL");
  const client = createApiClient((url, init) => fetch(new URL(url, baseURL), init));
  const auth = await client.register({
    email: "e2e-admin@example.com",
    password: "testpassword123",
    name: "E2E Admin",
  });
  if (!auth.user?.is_global_admin) {
    throw new Error("The first e2e account is not a global administrator; data-e2e was not clean");
  }
  process.env[ADMIN_TOKEN_ENV] = auth.token;
}
