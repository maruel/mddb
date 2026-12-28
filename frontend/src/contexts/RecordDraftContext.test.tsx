// Tests that a rejected record draft remembers which recovery step failed.

import { afterEach, beforeEach, describe, it } from "node:test";
import { cleanup, render, waitFor } from "@solidjs/testing-library";
import { expect } from "@tests/expect";
import { wireResponse } from "@tests/wire";
import { FetchRoutes } from "@tests/fetchRoutes";
import type { UserResponse } from "@sdk/types.gen";
import { APIError, createApi } from "../useApi";
import { AuthContext, type AuthContextValue } from "./AuthContext";
import { RecordDraftProvider, useRecordDrafts } from "./RecordDraftContext";

const TABLE = "/api/mddb/v1/workspaces/workspace/nodes/table/table";

let routes: FetchRoutes;
const fetchOriginal = globalThis.fetch;

const account: UserResponse = {
  id: "user",
  email: "user@example.test",
  name: "User",
  session_id: "session",
  settings: { theme: "light", language: "en" },
  created: new Date(1000),
  modified: new Date(1000),
  organizations: [],
  workspaces: [],
  workspace_id: "workspace",
};

// Mounts the provider, adds one draft, and returns the context.
function mount(): ReturnType<typeof useRecordDrafts> {
  const api = createApi(undefined, "session");
  const auth: AuthContextValue = {
    user: () => account,
    identity: () => 1,
    ready: () => true,
    frontendIdentity: () => null,
    api: () => api,
    wsApi: () => api.ws("workspace"),
    orgApi: () => null,
    login: () => undefined,
    setUser: () => undefined,
    logout: async () => undefined,
    refreshUser: async () => undefined,
  };
  let drafts: ReturnType<typeof useRecordDrafts> | undefined;
  render(() => (
    <AuthContext.Provider value={auth}>
      <RecordDraftProvider>
        {(() => {
          drafts = useRecordDrafts();
          return null;
        })()}
      </RecordDraftProvider>
    </AuthContext.Provider>
  ));
  if (!drafts) throw new Error("record drafts not mounted");
  drafts.add(1, "workspace", "table", "record", { Name: "Mine" });
  return drafts;
}

const notFound = () => wireResponse({ error: { code: "NOT_FOUND", message: "Gone" } }, { status: 404 });

describe("RecordDraftContext", () => {
  beforeEach(() => {
    routes = new FetchRoutes();
    globalThis.fetch = routes.fetch;
  });

  afterEach(() => {
    cleanup();
    globalThis.fetch = fetchOriginal;
    routes.verify();
  });

  it("reports a failed review as a failed load", async () => {
    routes.table({ [`GET ${TABLE}/records/record`]: notFound, [`GET ${TABLE}`]: notFound });
    const drafts = mount();
    const [draft] = drafts.drafts();
    await drafts.review(draft!.id);
    const failure = drafts.drafts()[0]?.failure;
    expect(failure?.action).toBe("loadRecord");
    expect(failure?.error).toBeInstanceOf(APIError);
  });

  it("reports a failed replacement as a failed save", async () => {
    routes.table({
      [`GET ${TABLE}/records/record`]: () =>
        wireResponse({
          id: "record",
          data: { Name: "Theirs" },
          revision: "r1",
          created: new Date(1000),
          modified: new Date(1000),
        }),
      [`GET ${TABLE}`]: () =>
        wireResponse({
          id: "table",
          title: "Table",
          properties: [],
          schema_revision: "s1",
          created: new Date(1000),
          modified: new Date(1000),
        }),
      [`POST ${TABLE}/records/record`]: notFound,
    });
    const drafts = mount();
    const id = drafts.drafts()[0]!.id;
    await drafts.review(id);
    await waitFor(() => expect(drafts.drafts()[0]?.review).not.toBeNull());
    expect(await drafts.save(id)).toBe(false);
    expect(drafts.drafts()[0]?.failure?.action).toBe("saveRecord");
  });
});
