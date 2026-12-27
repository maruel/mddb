// ProseMirror plugin that opens the slash command menu when "/" is typed and tracks its query until dismissal.

import { Plugin, PluginKey, type EditorState } from "prosemirror-state";
import type { EditorView } from "prosemirror-view";

export interface SlashMenuState {
  active: boolean;
  query: string;
  triggerPos: number;
  position: { top: number; left: number };
}

type TriggerState = Pick<SlashMenuState, "active" | "query" | "triggerPos">;

export const slashMenuKey = new PluginKey<TriggerState>("slashMenu");

const closed: TriggerState = { active: false, query: "", triggerPos: 0 };

type SlashMeta = { open: number } | { close: true };

// A typed "/" opens the menu only at the start of a block or after whitespace.
function opensAt(state: EditorState, pos: number): boolean {
  const $pos = state.doc.resolve(pos);
  if (!$pos.parent.isTextblock) return false;
  const before = $pos.parent.textBetween(0, $pos.parentOffset, "", "");
  return before === "" || /\s$/.test(before);
}

// The query is the text from the trigger, at triggerPos in state, to the cursor
// while both stay in one block and the text stays "/" followed by non-whitespace.
function follow(triggerPos: number, state: EditorState): TriggerState {
  const { selection } = state;
  if (!selection.empty) return closed;
  const { $from } = selection;
  if (!$from.parent.isTextblock || triggerPos < $from.start() || triggerPos >= $from.pos) return closed;
  const text = state.doc.textBetween(triggerPos, $from.pos, "", "");
  return /^\/\S*$/.test(text) ? { active: true, query: text.slice(1), triggerPos } : closed;
}

/**
 * Creates the slash command plugin. Only a typed "/" opens the menu; moving the
 * cursor back next to a dismissed "/query" leaves it closed, so Enter and the
 * arrow keys keep their editing meaning there.
 */
export function createSlashCommandPlugin(onStateChange: (state: SlashMenuState) => void): Plugin<TriggerState> {
  const notify = (view: EditorView, trigger: TriggerState) => {
    if (!trigger.active) {
      onStateChange({ ...trigger, position: { top: 0, left: 0 } });
      return;
    }
    let position = { top: 0, left: 0 };
    try {
      const coords = view.coordsAtPos(trigger.triggerPos);
      position = { top: coords.bottom + 4, left: coords.left };
    } catch {
      // The menu hides itself until it has a position.
    }
    onStateChange({ ...trigger, position });
  };

  return new Plugin<TriggerState>({
    key: slashMenuKey,

    state: {
      init: () => closed,
      apply(tr, trigger, _oldState, newState) {
        const meta = tr.getMeta(slashMenuKey) as SlashMeta | undefined;
        if (meta && "close" in meta) return closed;
        if (meta && "open" in meta) return follow(meta.open, newState);
        if (!trigger.active || (!tr.docChanged && !tr.selectionSet)) return trigger;
        const mapped = tr.mapping.mapResult(trigger.triggerPos, 1);
        return mapped.deleted ? closed : follow(mapped.pos, newState);
      },
    },

    view(editorView) {
      // A replaced editor state recreates this view with a closed menu.
      notify(editorView, slashMenuKey.getState(editorView.state) ?? closed);
      return {
        update(view, prevState) {
          const trigger = slashMenuKey.getState(view.state) ?? closed;
          // An active menu follows its anchor through every update.
          if (trigger.active || trigger !== slashMenuKey.getState(prevState)) notify(view, trigger);
        },
      };
    },

    props: {
      handleTextInput(view, from, to, text) {
        if (text !== "/" || !opensAt(view.state, from)) return false;
        // Replacing from..to leaves the typed "/" at from.
        view.dispatch(view.state.tr.insertText(text, from, to).setMeta(slashMenuKey, { open: from }));
        return true;
      },

      handleKeyDown(view, event) {
        if (!slashMenuKey.getState(view.state)?.active) return false;

        // While the menu lists commands, its capture-phase listener takes the arrows, Enter and Tab before the
        // editor sees them. With no match, the arrows and Tab do nothing while the menu stays open, and Enter keeps
        // its editing meaning.
        if (event.key === "ArrowDown" || event.key === "ArrowUp" || event.key === "Tab") {
          return true;
        }

        if (event.key === "Escape") {
          closeSlashMenu(view);
          return true;
        }

        return false;
      },
    },
  });
}

/**
 * Close the slash menu programmatically.
 */
export function closeSlashMenu(view: EditorView): void {
  view.dispatch(view.state.tr.setMeta(slashMenuKey, { close: true }));
}
