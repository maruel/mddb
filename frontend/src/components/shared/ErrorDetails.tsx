// Collapsed technical details of an error, shared by the Alert and TransientFeedback.

import { useI18n } from "../../i18n";
import styles from "./ErrorDetails.module.css";

export interface ErrorDetailsProps {
  /** Untranslated diagnostic text, such as an ErrorMessage's details, a stack, or a remote's output. */
  details: string;
}

/** Shows details collapsed under "Details", across the full width of its host's wrapping flex row. */
export function ErrorDetails(props: ErrorDetailsProps) {
  const { errorMessages } = useI18n();
  return (
    <details class={styles.details}>
      <summary>{errorMessages().errorDetails}</summary>
      <pre>{props.details}</pre>
    </details>
  );
}
