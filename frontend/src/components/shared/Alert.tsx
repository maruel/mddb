// Shared alert that reports an error blocking a page or region, with optional recovery actions and technical details.

import { Show, type JSX, type ParentProps } from "solid-js";
import ErrorIcon from "@material-symbols/svg-400/outlined/error.svg?solid";
import { useI18n } from "../../i18n";
import styles from "./Alert.module.css";

export interface AlertProps extends ParentProps {
  /** Recovery controls, such as a Retry Button of size "touch", that follow the message and wrap below it on narrow regions. */
  actions?: JSX.Element;
  /** Places the alert in its host, such as its margins. */
  class?: string;
  /**
   * Untranslated diagnostic text, such as a stack or a remote's output, shown collapsed under "Technical
   * details" across the alert's width. The message itself stays translated.
   */
  details?: string;
}

/**
 * Reports an error that blocks a page or region, such as a failed load or a refused form. A field keeps its
 * inline error, and a background action reports through TransientFeedback.
 */
export function Alert(props: AlertProps) {
  const { t } = useI18n();
  return (
    <div class={`${styles.alert} ${props.class ?? ""}`} role="alert">
      <ErrorIcon class={styles.icon} aria-hidden="true" />
      <div class={styles.message}>{props.children}</div>
      <Show when={props.actions}>
        <div class={styles.actions}>{props.actions}</div>
      </Show>
      <Show when={props.details}>
        {(details) => (
          <details class={styles.details}>
            <summary>{t("recovery.technicalDetails")}</summary>
            <pre>{details()}</pre>
          </details>
        )}
      </Show>
    </div>
  );
}
