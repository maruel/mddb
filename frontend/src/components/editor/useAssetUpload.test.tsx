// Tests that a refused asset upload throws the server's error for errorMessage.

import { afterEach, it } from "node:test";
import { cleanup, render } from "@solidjs/testing-library";
import { expect, vi } from "@tests/expect";
import { isAPIError } from "@gomodedev/gomode/web/Errors";
import { I18nProvider } from "../../i18n";
import { useAssetUpload, type UseAssetUploadReturn } from "./useAssetUpload";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

it("throws the server's error for a refused upload", async () => {
  vi.spyOn(globalThis, "fetch").mockResolvedValue(
    Response.json(
      {
        error: { code: "QUOTA_EXCEEDED", message: "Quota exceeded: maximum 1024 asset bytes allowed" },
        details: { resource: "asset bytes", limit: 1024 },
      },
      { status: 429 },
    ),
  );
  let upload: UseAssetUploadReturn | undefined;
  render(() => (
    <I18nProvider>
      {(() => {
        upload = useAssetUpload({ wsId: "ws", nodeId: "node" });
        return null;
      })()}
    </I18nProvider>
  ));
  if (!upload) throw new Error("upload hook not mounted");
  const file = new File(["<svg/>"], "photo.svg", { type: "image/svg+xml" });
  const err: unknown = await upload.uploadFile(file).catch((e: unknown) => e);
  expect(isAPIError(err)).toBe(true);
  expect(err).toMatchObject({ status: 429, code: "QUOTA_EXCEEDED", details: { resource: "asset bytes", limit: 1024 } });
});
