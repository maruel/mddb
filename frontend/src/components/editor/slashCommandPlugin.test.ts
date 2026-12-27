// Tests that only a typed "/" opens the slash menu and that a dismissed trigger stays closed.
import { describe, it, afterEach } from "node:test";
import { expect } from "@tests/expect";
import { TextSelection } from "prosemirror-state";
import { EditorView } from "prosemirror-view";
import { parseMarkdown } from "./markdown-parser";
import { createEditorState } from "./prosemirror-config";
import { closeSlashMenu, createSlashCommandPlugin, type SlashMenuState } from "./slashCommandPlugin";

let view: EditorView | undefined;
afterEach(() => {
  view?.destroy();
  view = undefined;
});

function mount(markdown: string) {
  const states: SlashMenuState[] = [];
  const plugin = createSlashCommandPlugin((state) => states.push(state));
  const editor = new EditorView(document.body.appendChild(document.createElement("div")), {
    state: createEditorState(parseMarkdown(markdown), [plugin]),
  });
  view = editor;
  const last = () => states.at(-1);
  // Types like the browser: handleTextInput first, then the default insertion.
  const type = (text: string) => {
    for (const ch of text) {
      const { from, to } = editor.state.selection;
      if (!editor.someProp("handleTextInput", (f) => f(editor, from, to, ch, () => editor.state.tr)))
        editor.dispatch(editor.state.tr.insertText(ch, from, to));
    }
  };
  const moveTo = (pos: number) =>
    editor.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, pos)));
  return { editor, plugin, last, type, moveTo };
}

describe("slash command plugin", () => {
  it("opens on a typed slash and follows its query", () => {
    const { editor, last, type } = mount("");
    type("/");
    expect(last()).toMatchObject({ active: true, query: "" });
    type("head");
    expect(last()).toMatchObject({ active: true, query: "head" });
    type(" ");
    expect(last()?.active).toBe(false);
    expect(editor.state.doc.textContent).toBe("/head ");
  });

  it("does not open on a slash inside a word", () => {
    const { last, type } = mount("");
    type("a/b");
    expect(last()?.active ?? false).toBe(false);
  });

  it("keeps a dismissed trigger closed when the cursor returns to it", () => {
    const { editor, last, type, moveTo } = mount("");
    type("/pag");
    expect(last()?.active).toBe(true);
    closeSlashMenu(editor);
    expect(last()?.active).toBe(false);
    moveTo(2);
    moveTo(editor.state.selection.$from.end());
    expect(last()?.active).toBe(false);
  });

  it("closes when the cursor leaves the query", () => {
    const { last, type, moveTo } = mount("");
    type("/head");
    moveTo(1);
    expect(last()?.active).toBe(false);
  });

  it("reports a closed menu when the editor state is replaced", () => {
    const { editor, plugin, last, type } = mount("");
    type("/");
    expect(last()?.active).toBe(true);
    editor.updateState(createEditorState(parseMarkdown("/"), [plugin]));
    expect(last()?.active).toBe(false);
  });
});
