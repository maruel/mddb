// Tests that errorMessage explains each family of failures in the user's language.

import { describe, it } from "node:test";
import * as i18n from "@solid-primitives/i18n";
import { expect } from "@tests/expect";
import { APIError } from "@sdk/api.gen";
import { dict as en } from "./dictionaries/en";
import { dict as fr } from "./dictionaries/fr";
import { errorMessage, LocalizedError, type ErrorMessageOptions } from "./errors";
import type { Dictionary, Locale } from "./types";

// Returns errorMessage bound to the translations of dict, as the I18nProvider binds it.
function describeIn(dict: Dictionary, locale: Locale) {
  const flat: Record<string, string> = {};
  for (const [key, value] of Object.entries(i18n.flatten({ ...dict }))) {
    if (typeof value === "string") flat[key] = value;
  }
  const translate = i18n.translator(() => flat, i18n.resolveTemplate);
  const t = (key: string, args?: Record<string, string | number>) => translate(key, args) ?? "";
  return (err: unknown, options: ErrorMessageOptions) => errorMessage(err, options, t, locale);
}

const message = describeIn(en, "en");

describe("errorMessage", () => {
  it("leads with the action and explains the code", () => {
    expect(message(new APIError(404, "NOT_FOUND"), { action: "load" })).toBe(
      "Could not load. It was not found. It may have been deleted.",
    );
  });

  it("never shows the server's message", () => {
    const err = new APIError(403, "FORBIDDEN");
    err.message = "workspace access denied for user 42";
    expect(message(err, {})).toBe("You do not have permission to do this.");
  });

  it("explains an unknown code generically", () => {
    expect(message(new APIError(418, "TEAPOT"), {})).toBe("An unexpected error occurred.");
    expect(message("TEAPOT", {})).toBe("An unexpected error occurred.");
  });

  describe("flows", () => {
    it("override the codes they explain differently", () => {
      expect(message("EXPIRED", { flow: "oauth" })).toBe("Sign-in timed out or started in another browser. Try again.");
      expect(message("EXPIRED", { flow: "verifyEmail" })).toBe("This link expired. Links work for 24 hours.");
      expect(message(new APIError(404, "NOT_FOUND"), { action: "load", flow: "invitation" })).toBe(
        "Could not load. This invitation is unavailable or expired.",
      );
      expect(message(new APIError(401, "UNAUTHORIZED"), { flow: "signIn" })).toBe("Incorrect email or password.");
      expect(message(new APIError(401, "UNAUTHORIZED"), { action: "save", flow: "password" })).toBe(
        "Could not save. The current password is wrong.",
      );
    });

    it("explain other codes generally", () => {
      expect(message("INTERNAL_ERROR", { flow: "verifyEmail" })).toBe("The server failed. Try again later.");
      expect(message(new APIError(401, "UNAUTHORIZED"), {})).toBe("Your session ended. Sign in again.");
    });

    it("explain a field error by its field", () => {
      const password = new APIError(400, "INVALID_FORMAT", { field: "password" });
      expect(message(password, { flow: "register" })).toBe("Use at least 8 characters, with a letter and a digit.");
      expect(message(password, { flow: "signIn" })).toBe("A field has an invalid value.");
      expect(message(new APIError(400, "MISSING_FIELD", { field: "email" }), { flow: "signIn" })).toBe(
        "Enter a valid email address.",
      );
    });
  });

  describe("RATE_LIMITED", () => {
    it("says how long to wait from Retry-After seconds", () => {
      expect(message(new APIError(429, "RATE_LIMITED", undefined, "30"), {})).toBe(
        "Too many attempts. Wait 30 seconds and try again.",
      );
    });

    it("rounds a long wait up to minutes or hours", () => {
      expect(message(new APIError(429, "RATE_LIMITED", undefined, "61"), {})).toBe(
        "Too many attempts. Wait 2 minutes and try again.",
      );
      expect(message(new APIError(429, "RATE_LIMITED", undefined, "3600"), {})).toBe(
        "Too many attempts. Wait 1 hour and try again.",
      );
    });

    it("reads an HTTP-date Retry-After", () => {
      const date = new Date(Date.now() + 45_000).toUTCString();
      expect(message(new APIError(429, "RATE_LIMITED", undefined, date), {})).toMatch(
        /^Too many attempts\. Wait (4[4-6]) seconds and try again\.$/,
      );
    });

    it("falls back to the retry_after_seconds detail", () => {
      expect(message(new APIError(429, "RATE_LIMITED", { retry_after_seconds: 1 }), {})).toBe(
        "Too many attempts. Wait 1 second and try again.",
      );
    });

    it("treats a plain-text 429 as a rate limit", () => {
      expect(message(new APIError(429, "UNKNOWN", undefined, "5"), {})).toBe(
        "Too many attempts. Wait 5 seconds and try again.",
      );
    });

    it("asks to wait a moment without a known wait, such as after a redirect", () => {
      expect(message("RATE_LIMITED", { flow: "oauth" })).toBe("Too many attempts. Wait a moment and try again.");
    });

    it("formats the wait in the user's language", () => {
      // Intl separates the number and the unit with a no-break space in French.
      expect(describeIn(fr, "fr")(new APIError(429, "RATE_LIMITED", undefined, "30"), {})).toBe(
        "Trop de tentatives. Patientez 30\u00a0secondes, puis réessayez.",
      );
    });
  });

  describe("limits", () => {
    it("names the exhausted quota and its limit", () => {
      expect(
        message(new APIError(429, "QUOTA_EXCEEDED", { resource: "pages", limit: 1000 }), { action: "create" }),
      ).toBe("Could not create. This workspace reached its page limit: 1,000.");
      expect(message(new APIError(429, "QUOTA_EXCEEDED", { resource: "storage bytes", limit: 1024 ** 3 }), {})).toBe(
        "This workspace reached its storage limit: 1.0 GB.",
      );
    });

    it("explains an unnamed quota generally", () => {
      expect(message(new APIError(429, "QUOTA_EXCEEDED", { resource: "widgets", limit: 3 }), {})).toBe(
        "A usage limit was reached. Ask an administrator to raise it.",
      );
    });

    it("names a refused link or submodule", () => {
      expect(message(new APIError(422, "UNSUPPORTED_CONTENT", { path: "a/link" }), { action: "pull" })).toBe(
        "Could not pull. The remote holds a/link, a link or submodule, which a workspace cannot store.",
      );
    });

    it("lets a flow override a quota", () => {
      expect(message(new APIError(429, "QUOTA_EXCEEDED", { resource: "users", limit: 5 }), { flow: "oauth" })).toBe(
        "This server has reached its account limit. Ask its administrator to raise it.",
      );
    });

    it("states the upload limit", () => {
      expect(message(new APIError(413, "PAYLOAD_TOO_LARGE", { max_bytes: 10 * 1024 * 1024 }), {})).toBe(
        "The upload is too large. The limit is 10.0 MB.",
      );
    });
  });

  describe("transport failures", () => {
    it("explains an unreachable server", () => {
      expect(message(new TypeError("Failed to fetch"), { action: "save" })).toBe(
        "Could not save. Could not reach the server. Check your connection.",
      );
    });

    it("explains a timeout", () => {
      expect(message(new DOMException("signal timed out", "TimeoutError"), {})).toBe(
        "The server did not respond in time. Try again.",
      );
    });

    it("explains a proxy failure", () => {
      expect(message(new APIError(502, "UNKNOWN"), {})).toBe("The server is unavailable. Try again later.");
    });
  });

  it("shows a localized error's message as the cause", () => {
    expect(message(new LocalizedError("Already translated."), { action: "save" })).toBe(
      "Could not save. Already translated.",
    );
  });

  it("explains anything else generically", () => {
    expect(message(new Error("boom"), {})).toBe("An unexpected error occurred.");
    expect(message(null, {})).toBe("An unexpected error occurred.");
  });
});
