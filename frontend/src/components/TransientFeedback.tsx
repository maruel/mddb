// Live-region feedback for workspace operation failures: dismissed on a timer, or by the user when it has details.

import { createEffect, on, onCleanup } from "solid-js";
import { ErrorDetails } from "@gomodedev/gomode/web/ErrorDetails";
import { useI18n } from "../i18n";
import CloseIcon from "@material-symbols/svg-400/outlined/close.svg?solid";
import { IconButton } from "./shared";
import styles from "./TransientFeedback.module.css";

const DISMISS_AFTER_MS = 8_000;

interface TransientFeedbackProps {
  message: string;
  /** The failure's technical details, shown collapsed; feedback with details stays until the user dismisses it. */
  details?: string | null;
  onDismiss: () => void;
}

export function TransientFeedback(props: TransientFeedbackProps) {
  const { t, errorMessages } = useI18n();
  let dismissTimer: number | undefined;

  const clearDismissTimer = () => {
    if (dismissTimer !== undefined) {
      window.clearTimeout(dismissTimer);
      dismissTimer = undefined;
    }
  };

  createEffect(
    on(
      () => [props.message, props.details],
      () => {
        clearDismissTimer();
        if (!props.details) dismissTimer = window.setTimeout(props.onDismiss, DISMISS_AFTER_MS);
      },
    ),
  );

  onCleanup(() => {
    clearDismissTimer();
  });

  return (
    <div class={styles.feedback} role="alert" aria-live="assertive" aria-atomic="true" data-testid="workspace-feedback">
      <span class={styles.message}>{props.message}</span>
      <IconButton
        variant="ghost"
        class={styles.dismiss}
        onClick={props.onDismiss}
        aria-label={t("common.close") || "Close"}
        title={t("common.close") || "Close"}
      >
        <CloseIcon aria-hidden="true" />
      </IconButton>
      <ErrorDetails details={props.details} messages={errorMessages()} />
    </div>
  );
}
