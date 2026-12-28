// Reports a failed Git push or pull with its translated cause and, for a conflict, the pages it involves.

import { For, Show } from "solid-js";
import { A } from "@solidjs/router";
import { useI18n } from "../../i18n";
import { isAPIError } from "@gomodedev/gomode/web/Errors";
import { CodeError } from "../../i18n/errors";
import { nodeUrl } from "../../utils/urls";
import { Alert } from "../shared";
import styles from "./SyncFailureAlert.module.css";

interface ConflictPage {
  id: string;
  title: string;
}

export interface SyncFailureAlertProps {
  action: "push" | "pull";
  /**
   * Why the sync failed, for errorMessage; a CONFLICT APIError or CodeError lists its pages and files in its
   * details.
   */
  error: unknown;
  /** Untranslated Git output, shown under the alert's details after the error's own. */
  output?: string;
  wsId: string;
  wsName?: string;
  class?: string;
}

/**
 * Reports a failed sync, whether the user started it or the status records it. A conflict lists each
 * conflicting page by title, linked to it, and the files that belong to no page by path.
 */
export function SyncFailureAlert(props: SyncFailureAlertProps) {
  const { t, errorMessage } = useI18n();
  const details = () =>
    isAPIError(props.error) || props.error instanceof CodeError ? (props.error.details ?? null) : null;
  const message = () => errorMessage(props.error, { action: props.action, flow: "sync" });
  const pages = (): ConflictPage[] => {
    const list = details()?.pages;
    if (!Array.isArray(list)) return [];
    return list.flatMap((page: unknown) => {
      if (typeof page !== "object" || page === null) return [];
      const { id, title } = page as Record<string, unknown>;
      return typeof id === "string" && typeof title === "string" ? [{ id, title }] : [];
    });
  };
  const files = (): string[] => {
    const list = details()?.files;
    return Array.isArray(list) ? list.filter((file: unknown): file is string => typeof file === "string") : [];
  };
  return (
    <Alert
      class={props.class}
      details={[message().details, props.output]
        .filter((text) => text !== null && text !== undefined && text !== "")
        .join("\n\n")}
    >
      <p>{message().text}</p>
      <Show when={pages().length > 0 || files().length > 0}>
        <ul class={styles.conflicts}>
          <For each={pages()}>
            {(page) => (
              <li>
                <A href={nodeUrl(props.wsId, props.wsName, page.id, page.title)}>{page.title || t("table.untitled")}</A>
              </li>
            )}
          </For>
          <For each={files()}>
            {(file) => (
              <li>
                <code>{file}</code>
              </li>
            )}
          </For>
        </ul>
      </Show>
    </Alert>
  );
}
