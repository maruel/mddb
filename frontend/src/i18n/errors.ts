// mddb's causes for its server error codes, its action sentences, and its navigation error codes, on Go Mode's error model.

/**
 * Go Mode's error model classifies a failure and words "<Action>. <Cause>." with collapsed technical details; see
 * `@gomodedev/gomode/web/Errors`. mddb adds what is its own:
 *
 * - The sentence of each ErrorAction under `errors.actions`, which leads the message.
 * - The cause of each mddb ErrorCode under `errors.<CODE>`, overridden by `errors.<flow>.<CODE>` and, for a
 *   MISSING_FIELD or INVALID_FORMAT error about a field, by `errors.<flow>.fields.<field>`. A code whose cause
 *   is generic, such as NOT_FOUND, has no sentence: Go Mode words its HTTP status.
 * - Causes that read a code's details: the limit of QUOTA_EXCEEDED by resource and of PAYLOAD_TOO_LARGE, the
 *   path of UNSUPPORTED_CONTENT, and the retry_after_seconds wait of RATE_LIMITED without Retry-After.
 * - A failure known only by its code, without an HTTP answer: a navigation's `error=<CODE>`, passed as the
 *   string, or a CodeError, such as a recorded sync failure.
 */

import {
  describeCause,
  describeError,
  describeStatement,
  errorMessage as wordError,
  formatWait,
  type CodeCause,
  type ErrorCause,
  type ErrorDescription,
  type ErrorMessage,
} from "@gomodedev/gomode/web/Errors";
import type { ErrorMessages } from "@gomodedev/gomode/web/ErrorMessages";
import {
  ErrorCodeBadRequest,
  ErrorCodeConflict,
  ErrorCodeForbidden,
  ErrorCodeInternal,
  ErrorCodeInvalidFormat,
  ErrorCodeMissingField,
  ErrorCodeNotFound,
  ErrorCodePayloadTooLarge,
  ErrorCodeQuotaExceeded,
  ErrorCodeRateLimited,
  ErrorCodeUnauthorized,
  ErrorCodeUnsupportedContent,
  type ErrorCode,
} from "@sdk/types.gen";
import type { Locale } from "./types";
import { formatBytes } from "../utils/bytes";

type Translate = (key: string, args?: Record<string, string | number>) => string;

/** Names the operation that failed. Its sentence under `errors.actions` leads the message. */
export type ErrorAction =
  | "acceptInvitation"
  | "addRemote"
  | "autoSave"
  | "changePassword"
  | "confirmAccess"
  | "copyDraft"
  | "createOrganization"
  | "createPage"
  | "createRecord"
  | "createView"
  | "createWorkspace"
  | "deletePage"
  | "deleteRecord"
  | "import"
  | "invite"
  | "joinWorkspace"
  | "link"
  | "loadHistory"
  | "loadInvitation"
  | "loadInvitations"
  | "loadMembers"
  | "loadNotificationSettings"
  | "loadOrganization"
  | "loadPage"
  | "loadRecord"
  | "loadRecords"
  | "loadRepositories"
  | "loadServerDetails"
  | "loadServerSettings"
  | "loadSessions"
  | "loadSettings"
  | "loadSubpages"
  | "loadVersion"
  | "loadWorkspace"
  | "loadWorkspaceSettings"
  | "movePage"
  | "openWorkspace"
  | "pull"
  | "push"
  | "register"
  | "removeMember"
  | "removeRemote"
  | "revokeInvitation"
  | "saveEmailSettings"
  | "saveNotificationSettings"
  | "saveOrganization"
  | "savePage"
  | "saveQuotas"
  | "saveRecord"
  | "saveSettings"
  | "saveSyncSettings"
  | "saveTable"
  | "saveView"
  | "saveWorkspaceSettings"
  | "sendVerification"
  | "setupWorkspace"
  | "signIn"
  | "signOutSession"
  | "switchWorkspace"
  | "unlink"
  | "updateRole"
  | "upload"
  | "verifyEmail";

/** Names a flow whose explanation of some codes differs from the general one; see the file comment. */
export type ErrorFlow = "invitation" | "oauth" | "password" | "register" | "signIn" | "sync" | "verifyEmail";

export interface ErrorMessageOptions {
  action: ErrorAction;
  flow?: ErrorFlow;
  /** Fills {{name}} in the action's sentence, such as the view of saveView. */
  name?: string;
  /**
   * A translated sentence that replaces the cause, for a failure whose consequence the host knows better than its
   * classification, such as a save whose outcome is unknown. The details still come from the failure.
   */
  cause?: string;
}

/**
 * A failure known only by its server error code and details, without an HTTP answer, such as a sync failure
 * that the sync status recorded.
 */
export class CodeError extends Error {
  override readonly name = "CodeError";

  constructor(
    readonly code: string,
    readonly details: Readonly<Record<string, unknown>> | null,
  ) {
    super(code);
  }
}

/**
 * The generic cause of each code that has no mddb sentence, for a failure without an HTTP status. With one, Go
 * Mode words the status instead.
 */
const genericCodeCauses = {
  [ErrorCodeBadRequest]: "rejected",
  [ErrorCodeConflict]: "conflict",
  [ErrorCodeForbidden]: "forbidden",
  [ErrorCodeInternal]: "server",
  [ErrorCodeNotFound]: "notFound",
  [ErrorCodePayloadTooLarge]: "tooLarge",
  [ErrorCodeRateLimited]: "rateLimited",
  [ErrorCodeUnauthorized]: "unauthorized",
} as const satisfies Partial<Record<ErrorCode, ErrorCause>>;

/** The ErrorCodes whose cause Go Mode words; the others have a sentence under `errors.<CODE>`. */
export type GenericErrorCode = keyof typeof genericCodeCauses;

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
 * Returns the text and technical details for err: the action's sentence, then the cause. err is anything a
 * failed call throws, a CodeError, or a navigation's error code string. The server's own message is English for
 * logs and shows only in the details.
 */
export function errorMessage(
  err: unknown,
  options: ErrorMessageOptions,
  t: Translate,
  locale: Locale,
  messages: ErrorMessages,
): ErrorMessage {
  const cause: CodeCause = (failure) =>
    codeSentence(failure.code, failure.details, failure.retryAfterSeconds, options.flow, t, locale, messages);
  const action = t(`errors.actions.${options.action}`, options.name === undefined ? undefined : { name: options.name });
  const message = wordError(
    action,
    describeError(err, (e) => describeCode(e, options.flow, t, locale, messages)),
    messages,
    cause,
  );
  return options.cause === undefined ? message : { text: `${action} ${options.cause}`, details: message.details };
}

// Classifies a failure known only by its code; the code shows in the details.
function describeCode(
  err: unknown,
  flow: ErrorFlow | undefined,
  t: Translate,
  locale: Locale,
  messages: ErrorMessages,
): ErrorDescription | null {
  const [code, details] =
    typeof err === "string" ? [err, null] : err instanceof CodeError ? [err.code, err.details] : [null, null];
  if (code === null) return null;
  const sentence = codeSentence(code, details, null, flow, t, locale, messages);
  if (sentence !== null) return describeStatement(sentence, code);
  const generic: ErrorCause | undefined = (genericCodeCauses as Partial<Record<string, ErrorCause>>)[code];
  return describeCause(generic ?? "unexpected", code);
}

// mddb's sentence for code, or null to let Go Mode word the failure's status. wait is Retry-After's.
function codeSentence(
  code: string,
  details: Readonly<Record<string, unknown>> | null,
  wait: number | null,
  flow: ErrorFlow | undefined,
  t: Translate,
  locale: Locale,
  messages: ErrorMessages,
): string | null {
  if (flow !== undefined) {
    const field = details?.["field"];
    if ((code === ErrorCodeMissingField || code === ErrorCodeInvalidFormat) && typeof field === "string") {
      const byField = t(`errors.${flow}.fields.${field}`);
      if (byField) return byField;
    }
    const byFlow = t(`errors.${flow}.${code}`);
    if (byFlow) return byFlow;
  }
  switch (code) {
    case ErrorCodeRateLimited: {
      const seconds = details?.["retry_after_seconds"];
      if (wait !== null || typeof seconds !== "number" || seconds < 0) return null;
      const worded = formatWait(Math.max(1, Math.ceil(seconds)), messages.errorLocale);
      return messages.errorRateLimitedFor.replace("{wait}", worded);
    }
    case ErrorCodeQuotaExceeded: {
      const quota = quotaSentence(details, t, locale);
      if (quota !== null) return quota;
      break;
    }
    case ErrorCodePayloadTooLarge: {
      const maxBytes = details?.["max_bytes"];
      return typeof maxBytes === "number"
        ? t("errors.payloadTooLargeLimit", { limit: formatBytes(maxBytes, locale, t) })
        : null;
    }
    case ErrorCodeUnsupportedContent: {
      const path = details?.["path"];
      if (typeof path === "string") return t("errors.unsupportedContentPath", { path });
      break;
    }
  }
  return t(`errors.${code}`) || null;
}

function quotaSentence(details: Readonly<Record<string, unknown>> | null, t: Translate, locale: Locale): string | null {
  const resource = details?.["resource"];
  const limit = details?.["limit"];
  if (typeof resource !== "string" || typeof limit !== "number") return null;
  const key = quotaKeys[resource];
  if (!key) return null;
  const shown = byteQuotas.includes(resource)
    ? formatBytes(limit, locale, t)
    : new Intl.NumberFormat(locale).format(limit);
  return t(`errors.quota.${key}`, { limit: shown });
}
