// Settings panel tabs that collapse into one select showing the current tab when the row no longer fits.

import { createSignal, For, onCleanup, onMount } from "solid-js";
import styles from "./SettingsTabs.module.css";

interface SettingsTab<T extends string> {
  id: T;
  label: string;
}

interface SettingsTabsProps<T extends string> {
  /** Accessible name of the group and of the collapsed select. */
  label: string;
  tabs: readonly SettingsTab<T>[];
  active: T;
  onChange: (id: T) => void;
}

export default function SettingsTabs<T extends string>(props: SettingsTabsProps<T>) {
  let container!: HTMLDivElement;
  let row!: HTMLDivElement;
  const [collapsed, setCollapsed] = createSignal(false);

  onMount(() => {
    // The row stays laid out at the container width while collapsed, so its
    // overflow measures whether every tab fits at the current width and text size.
    const observer = new ResizeObserver(() => setCollapsed(row.scrollWidth > row.clientWidth));
    observer.observe(container);
    observer.observe(row);
    onCleanup(() => observer.disconnect());
  });

  return (
    <div ref={container} class={styles.container} classList={{ [styles.collapsed]: collapsed() }}>
      <div ref={row} class={styles.row} role="group" aria-label={props.label} inert={collapsed()}>
        <For each={props.tabs}>
          {(tab) => (
            <button
              type="button"
              class={styles.tab}
              aria-current={tab.id === props.active ? "true" : undefined}
              onClick={() => props.onChange(tab.id)}
            >
              {tab.label}
            </button>
          )}
        </For>
      </div>
      <select
        class={styles.select}
        aria-label={props.label}
        value={props.active}
        onChange={(e) => {
          const tab = props.tabs.find((candidate) => candidate.id === e.currentTarget.value);
          if (tab) props.onChange(tab.id);
        }}
      >
        <For each={props.tabs}>{(tab) => <option value={tab.id}>{tab.label}</option>}</For>
      </select>
    </div>
  );
}
