// Turns any error, such as an APIError, a network failure, or a navigation error code, into translated text.

import { APIError } from "@sdk/api.gen";
import {
  ErrorCodeInvalidFormat,
  ErrorCodeMissingField,
  ErrorCodePayloadTooLarge,
  ErrorCodeQuotaExceeded,
  ErrorCodeRateLimited,
  ErrorCodeUnsupportedContent,
} from "@sdk/types.gen";
import type { Locale } from "./types";
import { formatBytes } from "../utils/bytes";

type Translate = (key: string, args?: Record<string, string | number>) => string;

/**
 * Names the operation that failed. Its sentence under `errors.actions` leads the message, so the user reads what
 * failed before why.
 */
export type ErrorAction =
  | "acceptInvitation"
  | "addRemote"
  | "autoSave"
  | "copyDraft"
  | "create"
  | "delete"
  | "import"
  | "invite"
  | "link"
  | "load"
  | "loadSessions"
  | "move"
  | "pull"
  | "push"
  | "removeMember"
  | "removeRemote"
  | "save"
  | "sendVerification"
  | "signOutSession"
  | "switchWorkspace"
  | "unlink"
  | "updateRole"
  | "upload";

/**
 * Names a flow whose explanation of some codes differs from the general one. `errors.<flow>.<CODE>` overrides
 * `errors.<CODE>`, and `errors.<flow>.fields.<field>` overrides a MISSING_FIELD or INVALID_FORMAT error about
 * that field.
 */
export type ErrorFlow = "invitation" | "oauth" | "password" | "register" | "signIn" | "sync" | "verifyEmail";

/** An error whose message is already the user's translated text, such as a client-side check. */
export class LocalizedError extends Error {}

export interface ErrorMessageOptions {
  action?: ErrorAction;
  flow?: ErrorFlow;
}

// The quota resources that the server names in QUOTA_EXCEEDED details, mapped to their key under errors.quota.
// The server owns the names: content.QuotaError and identity.QuotaResource in backend/internal/storage.
const quotaKeys: Readonly<Record<string, string>> = {
  "asset bytes": "assetBytes",
  "columns per table": "columnsPerTable",
  "guests per org": "guestsPerOrg",
  "members per org": "membersPerOrg",
  "members per workspace": "membersPerWorkspace",
  "organization storage": "organizationStorage",
  organizations: "organizations",
  "organizations per user": "organizationsPerUser",
  pages: "pages",
  "records per table": "recordsPerTable",
  "storage bytes": "storageBytes",
  "tables per workspace": "tablesPerWorkspace",
  "total storage": "totalStorage",
  users: "users",
  workspaces: "workspaces",
  "workspaces per org": "workspacesPerOrg",
};

// Quota resources whose limit is a byte count.
const byteQuotas: readonly string[] = ["asset bytes", "organization storage", "storage bytes", "total storage"];

/**
 * Returns the translated text for err: the action's sentence, when given, then the cause. err is an APIError, a
 * string ErrorCode such as one a server redirect carries, or anything a failed call throws. The cause uses the
 * error's details: the wait of RATE_LIMITED, the limit of QUOTA_EXCEEDED and PAYLOAD_TOO_LARGE, and the field
 * of a flow's field errors. The server's own message is English for logs and never shows.
 */
export function errorMessage(err: unknown, options: ErrorMessageOptions, t: Translate, locale: Locale): string {
  const cause = errorCause(err, options.flow, t, locale);
  return options.action ? `${t(`errors.actions.${options.action}`)} ${cause}` : cause;
}

function errorCause(err: unknown, flow: ErrorFlow | undefined, t: Translate, locale: Locale): string {
  if (typeof err === "string") return codeCause(err, flow, t);
  if (err instanceof LocalizedError) return err.message;
  if (err instanceof APIError) {
    // A body that is not the error model, such as a proxy's plain-text 429 or 502, keeps its status.
    if (err.code === "UNKNOWN" && err.status >= 500) return t("errors.serverUnavailable");
    const code = err.code === "UNKNOWN" && err.status === 429 ? ErrorCodeRateLimited : err.code;
    if (flow && (code === ErrorCodeMissingField || code === ErrorCodeInvalidFormat)) {
      const field = err.details?.field;
      const text = typeof field === "string" ? t(`errors.${flow}.fields.${field}`) : "";
      if (text) return text;
    }
    if (code === ErrorCodeRateLimited) {
      const seconds = retryAfterSeconds(err);
      if (seconds !== null) return t("errors.rateLimitedWait", { wait: formatWait(seconds, locale) });
    }
    if (!flow || !t(`errors.${flow}.${code}`)) {
      const quota = code === ErrorCodeQuotaExceeded ? quotaCause(err.details, t, locale) : "";
      if (quota) return quota;
      const maxBytes = err.details?.max_bytes;
      if (code === ErrorCodePayloadTooLarge && typeof maxBytes === "number") {
        return t("errors.payloadTooLargeLimit", { limit: formatBytes(maxBytes, locale, t) });
      }
      const path = err.details?.path;
      if (code === ErrorCodeUnsupportedContent && typeof path === "string") {
        return t("errors.unsupportedContentPath", { path });
      }
    }
    return codeCause(code, flow, t);
  }
  // fetch rejects with a TypeError when the request cannot reach the server; the SDK aborts with a TimeoutError
  // after its deadline.
  if (err instanceof TypeError) return t("errors.network");
  if (err instanceof DOMException && err.name === "TimeoutError") return t("errors.timeout");
  return t("errors.unknown");
}

function codeCause(code: string, flow: ErrorFlow | undefined, t: Translate): string {
  return (flow ? t(`errors.${flow}.${code}`) : "") || t(`errors.${code}`) || t("errors.unknown");
}

function quotaCause(details: Record<string, unknown> | undefined, t: Translate, locale: Locale): string {
  const resource = details?.resource;
  const limit = details?.limit;
  if (typeof resource !== "string" || typeof limit !== "number") return "";
  const key = quotaKeys[resource];
  if (!key) return "";
  const shown = byteQuotas.includes(resource)
    ? formatBytes(limit, locale, t)
    : new Intl.NumberFormat(locale).format(limit);
  return t(`errors.quota.${key}`, { limit: shown });
}

// Returns the wait that the Retry-After header, delay seconds or an HTTP date, or else the
// retry_after_seconds detail asks for, at least one second.
function retryAfterSeconds(err: APIError): number | null {
  const header = err.retryAfter?.trim() ?? "";
  if (/^\d+$/.test(header)) return Math.max(1, Number(header));
  const date = header ? Date.parse(header) : NaN;
  if (!Number.isNaN(date)) return Math.max(1, Math.ceil((date - Date.now()) / 1000));
  const detail = err.details?.retry_after_seconds;
  return typeof detail === "number" && detail >= 0 ? Math.max(1, Math.ceil(detail)) : null;
}

// Formats a wait in the largest whole unit that does not shorten it: "30 seconds", "2 minutes", "1 hour".
function formatWait(seconds: number, locale: Locale): string {
  const [value, unit] =
    seconds < 60
      ? [seconds, "second"]
      : seconds < 3600
        ? [Math.ceil(seconds / 60), "minute"]
        : [Math.ceil(seconds / 3600), "hour"];
  return new Intl.NumberFormat(locale, { style: "unit", unit, unitDisplay: "long" }).format(value);
}
