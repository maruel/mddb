// Tests that errorMessage words mddb's codes, flows, limits, and navigation codes in the user's language.

import { describe, it } from "node:test";
import * as i18n from "@solid-primitives/i18n";
import { defaultErrorMessages, type ErrorMessages } from "@gomodedev/gomode/web/ErrorMessages";
import { errorMessages as frErrorMessages } from "@gomodedev/gomode/web/ErrorMessages/fr";
import { expect } from "@tests/expect";
import { APIError } from "@sdk/api.gen";
import { dict as en } from "./dictionaries/en";
import { dict as fr } from "./dictionaries/fr";
import { CauseError } from "@gomodedev/gomode/web/Errors";
import { CodeError, errorMessage, type ErrorMessageOptions } from "./errors";
import type { Dictionary, Locale } from "./types";

// Returns errorMessage bound to the translations of dict, as the I18nProvider binds it.
function describeIn(dict: Dictionary, locale: Locale, messages: ErrorMessages) {
  const flat: Record<string, string> = {};
  for (const [key, value] of Object.entries(i18n.flatten({ ...dict }))) {
    if (typeof value === "string") flat[key] = value;
  }
  const translate = i18n.translator(() => flat, i18n.resolveTemplate);
  const t = (key: string, args?: Record<string, string | number>) => translate(key, args) ?? "";
  return (err: unknown, options: ErrorMessageOptions) => errorMessage(err, options, t, locale, messages);
}

const describeEn = describeIn(en, "en", defaultErrorMessages);
const message = (err: unknown, options: ErrorMessageOptions) => describeEn(err, options).text;

describe("errorMessage", () => {
  it("leads with the action and words an mddb code", () => {
    expect(message(new APIError(404, "NODE_NOT_FOUND"), { action: "loadPage" })).toBe(
      "Could not load the page. The page was not found. It may have been deleted.",
    );
  });

  it("lets Go Mode word a generic code by its status", () => {
    expect(message(new APIError(404, "NOT_FOUND"), { action: "loadPage" })).toBe(
      `Could not load the page. ${defaultErrorMessages.errorNotFound}`,
    );
  });

  it("shows the code, the server's message, and the request ID only in the details", () => {
    const err = new APIError(403, "FORBIDDEN", undefined, null, "req-1");
    err.message = "workspace access denied";
    expect(describeEn(err, { action: "saveSettings" })).toEqual({
      text: `Could not save your settings. ${defaultErrorMessages.errorForbidden}`,
      details: "FORBIDDEN: workspace access denied\nRequest ID: req-1",
    });
  });

  it("fills the action's name", () => {
    expect(message(new CauseError("It broke."), { action: "saveView", name: "Board" })).toBe(
      "Could not save the view “Board”. It broke.",
    );
  });

  describe("flows", () => {
    it("override the codes they explain differently", () => {
      expect(message(new APIError(404, "NOT_FOUND"), { action: "loadInvitation", flow: "invitation" })).toBe(
        "Could not open the invitation. This invitation is unavailable or expired.",
      );
      expect(message(new APIError(401, "UNAUTHORIZED"), { action: "signIn", flow: "signIn" })).toBe(
        "Could not sign in. Incorrect email or password.",
      );
      expect(message(new APIError(401, "UNAUTHORIZED"), { action: "changePassword", flow: "password" })).toBe(
        "Could not change the password. The current password is wrong.",
      );
    });

    it("explain a field error by its field", () => {
      const password = new APIError(400, "INVALID_FORMAT", { field: "password" });
      expect(message(password, { action: "register", flow: "register" })).toBe(
        "Could not create the account. Use at least 8 characters, with a letter and a digit.",
      );
      expect(message(password, { action: "signIn", flow: "signIn" })).toBe(
        "Could not sign in. A field has an invalid value.",
      );
      expect(
        message(new APIError(400, "MISSING_FIELD", { field: "email" }), { action: "signIn", flow: "signIn" }),
      ).toBe("Could not sign in. Enter a valid email address.");
    });

    it("let a flow override a quota", () => {
      const err = new APIError(429, "QUOTA_EXCEEDED", { resource: "users", limit: 5 });
      expect(message(err, { action: "signIn", flow: "oauth" })).toBe(
        "Could not sign in. This server has reached its account limit. Ask its administrator to raise it.",
      );
    });
  });

  describe("navigation codes", () => {
    it("word an mddb code with the flow's override and show the code in the details", () => {
      expect(describeEn("EXPIRED", { action: "verifyEmail", flow: "verifyEmail" })).toEqual({
        text: "Could not verify the email. This link expired. Links work for 24 hours.",
        details: "EXPIRED",
      });
      expect(message("EXPIRED", { action: "signIn", flow: "oauth" })).toBe(
        "Could not sign in. Sign-in timed out or started in another browser. Try again.",
      );
    });

    it("word a generic code with Go Mode's cause", () => {
      expect(message("INTERNAL_ERROR", { action: "verifyEmail", flow: "verifyEmail" })).toBe(
        `Could not verify the email. ${defaultErrorMessages.errorServer}`,
      );
      expect(message("RATE_LIMITED", { action: "signIn", flow: "oauth" })).toBe(
        `Could not sign in. ${defaultErrorMessages.errorRateLimited}`,
      );
    });

    it("word an unknown code as unexpected", () => {
      expect(describeEn("TEAPOT", { action: "signIn" })).toEqual({
        text: `Could not sign in. ${defaultErrorMessages.errorUnexpected}`,
        details: "TEAPOT",
      });
    });
  });

  it("words a recorded sync failure by its code and details", () => {
    expect(message(new CodeError("UNSUPPORTED_CONTENT", { path: "a/link" }), { action: "pull", flow: "sync" })).toBe(
      "Could not pull. The remote holds a/link, a link or submodule, which a workspace cannot store.",
    );
    expect(message(new CodeError("CONFLICT", null), { action: "push", flow: "sync" })).toBe(
      "Could not push. Your changes and the remote's changes touch the same pages. Resolve the conflict in the remote repository, then pull again.",
    );
  });

  describe("RATE_LIMITED", () => {
    it("falls back to the retry_after_seconds detail without Retry-After", () => {
      expect(message(new APIError(429, "RATE_LIMITED", { retry_after_seconds: 61 }), { action: "savePage" })).toBe(
        `Could not save the page. ${defaultErrorMessages.errorRateLimitedFor.replace("{wait}", "2 minutes")}`,
      );
    });

    it("prefers Retry-After", () => {
      const err = new APIError(429, "RATE_LIMITED", { retry_after_seconds: 3600 }, "30");
      expect(message(err, { action: "savePage" })).toBe(
        `Could not save the page. ${defaultErrorMessages.errorRateLimitedFor.replace("{wait}", "30 seconds")}`,
      );
    });

    it("words the wait in the catalog's language", () => {
      const err = new APIError(429, "RATE_LIMITED", { retry_after_seconds: 30 });
      // Intl separates the number and the unit with a no-break space in French.
      expect(describeIn(fr, "fr", frErrorMessages)(err, { action: "savePage" }).text).toBe(
        `Impossible d'enregistrer la page. ${frErrorMessages.errorRateLimitedFor.replace("{wait}", "30\u00a0secondes")}`,
      );
    });
  });

  describe("limits", () => {
    it("names the exhausted quota and its limit", () => {
      expect(
        message(new APIError(429, "QUOTA_EXCEEDED", { resource: "pages", limit: 1000 }), { action: "createPage" }),
      ).toBe("Could not create the page. This workspace reached its page limit: 1,000.");
      expect(
        message(new APIError(429, "QUOTA_EXCEEDED", { resource: "storage bytes", limit: 1024 ** 3 }), {
          action: "savePage",
        }),
      ).toBe("Could not save the page. This workspace reached its storage limit: 1.0 GB.");
    });

    it("explains an unnamed quota generally", () => {
      expect(
        message(new APIError(429, "QUOTA_EXCEEDED", { resource: "widgets", limit: 3 }), { action: "createPage" }),
      ).toBe("Could not create the page. A usage limit was reached. Ask an administrator to raise it.");
    });

    it("states the upload limit", () => {
      const err = new APIError(413, "PAYLOAD_TOO_LARGE", { max_bytes: 10 * 1024 * 1024 });
      expect(message(err, { action: "upload" })).toBe(
        "Could not upload the file. The upload is too large. The limit is 10.0 MB.",
      );
    });
  });
});
