// Tests that a refused asset upload reports the server's reason.

import { afterEach, it } from "node:test";
import { cleanup, render } from "@solidjs/testing-library";
import { expect, vi } from "@tests/expect";
import { useAssetUpload, type UseAssetUploadReturn } from "./useAssetUpload";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

it("shows the server's reason for a refused upload", async () => {
  vi.spyOn(globalThis, "fetch").mockResolvedValue(
    Response.json(
      {
        error: { code: "QUOTA_EXCEEDED", message: "Quota exceeded: maximum 1024 asset bytes allowed" },
        details: { resource: "asset bytes", limit: 1024 },
      },
      { status: 429 },
    ),
  );
  const logged = vi.spyOn(console, "error").mockImplementation(() => {});
  let upload: UseAssetUploadReturn | undefined;
  render(() => {
    upload = useAssetUpload({ wsId: "ws", nodeId: "node" });
    return null;
  });
  if (!upload) throw new Error("upload hook not mounted");
  const file = new File(["<svg/>"], "photo.svg", { type: "image/svg+xml" });
  expect(await upload.uploadFile(file)).toBeNull();
  expect(logged).toHaveBeenCalled();
  expect(upload.error()).toBe("Quota exceeded: maximum 1024 asset bytes allowed");
});
