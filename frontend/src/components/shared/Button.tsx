// Shared text button foundation for primary, secondary, ghost, and unstyled controls, with an optional touch size.

import { splitProps, type JSX } from "solid-js";
import styles from "./Button.module.css";

export type ButtonVariant = "primary" | "secondary" | "ghost" | "unstyled";

export interface ButtonProps extends JSX.ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  /**
   * "touch" gives the button a touch-sized target with its own padding and radius, as for the recovery
   * actions of an Alert. Without it, the host sizes the button.
   */
  size?: "touch";
}

export function Button(props: ButtonProps) {
  const [local, buttonProps] = splitProps(props, ["class", "size", "type", "variant"]);
  const variant = () => local.variant ?? "secondary";
  const type = () => local.type ?? "button";
  const variantClass = () => {
    switch (variant()) {
      case "primary":
        return styles.primary;
      case "ghost":
        return styles.ghost;
      case "unstyled":
        return styles.unstyled;
      case "secondary":
        return styles.secondary;
    }
  };

  const sizeClass = () => (local.size === "touch" ? styles.touch : "");

  return (
    <button
      {...buttonProps}
      class={`${styles.button} ${variantClass()} ${sizeClass()} ${local.class ?? ""}`}
      type={type()}
    />
  );
}
