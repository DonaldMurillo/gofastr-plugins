// Editing commands + input rules for the Rich Text editor (schema richtext-v1).
//
// All block-type toggles, list operations, color marks, links, and structural
// inserts (divider/callout/toggle/columns/image/table) live here. Input rules
// give markdown-style shortcuts (# heading, - list, > quote, ``` code, --- hr,
// [] task). List operations reuse prosemirror-schema-list's node-typed commands
// (wrapInList/liftListItem/splitListItem/sinkListItem), which work for both the
// standard list_item and our task_item since findWrapping derives the item type
// from the schema content spec.

import { NodeSelection, Selection, TextSelection } from "prosemirror-state";
import type { EditorState, Transaction, Command } from "prosemirror-state";
import type { NodeType, Node as PMNode, Mark } from "prosemirror-model";
import type { EditorView } from "prosemirror-view";

type DispatchFn = (tr: Transaction) => void;
import { toggleMark, setBlockType, wrapIn, chainCommands } from "prosemirror-commands";
import { undo as pmUndo, redo as pmRedo } from "prosemirror-history";
import {
  wrapInList,
  liftListItem,
  sinkListItem,
  splitListItem,
} from "prosemirror-schema-list";
import { InputRule, wrappingInputRule, textblockTypeInputRule } from "prosemirror-inputrules";
import { addRowAfter as pmAddRowAfter, goToNextCell as pmGoToNextCell, isInTable } from "prosemirror-tables";
import { nodes, marks, colorSlot, calloutVariant } from "./schema.ts";

/** The command of a block or mark this document's schema does not have. */
const none: Command = () => false;

// ---------------------------------------------------------------------------
// Helpers

/** If the (collapsed) selection sits in an empty paragraph, return its span. */
function emptyParagraphRange(state: EditorState) {
  const { $from, empty } = state.selection;
  if (!empty) return null;
  for (let d = $from.depth; d > 0; d--) {
    const node = $from.node(d);
    if (node.type === nodes.paragraph && node.childCount === 0) {
      return { start: $from.before(d), end: $from.after(d) };
    }
  }
  return null;
}

/** Position immediately after the top-level block holding the selection head. */
function afterTopBlock(selection: Selection) {
  return selection.$from.after(Math.max(1, Math.min(selection.$from.depth, 1)));
}

/** Resolve the first editable text position at or after `from`. */
function firstTextPos(doc: PMNode, from: number) {
  let found = -1;
  doc.nodesBetween(from, doc.content.size, (node: PMNode, pos: number) => {
    if (found > -1) return false;
    if (node.isTextblock) {
      found = pos + 1;
      return false;
    }
  });
  return found > -1 ? found : from;
}

/** Find the nearest ancestor of the selection of a given node type. */
function findAncestor(state: EditorState, type?: NodeType) {
  const { $from } = state.selection;
  for (let d = $from.depth; type && d > 0; d--) {
    if ($from.node(d).type === type) return { node: $from.node(d), pos: $from.before(d), depth: d };
  }
  return null;
}

// ---------------------------------------------------------------------------
// Marks

/** Turn a mark on or off, by its name in the schema. */
export function toggleNamed(name: string, attrs?: Record<string, unknown>): Command {
  const type = marks[name];
  return type ? toggleMark(type, attrs) : none;
}
export const toggleBold = () => toggleNamed("strong");
export const toggleItalic = () => toggleNamed("em");
export const toggleStrike = () => toggleNamed("strike");
export const toggleUnderline = () => toggleNamed("underline");
export const toggleInlineCode = () => toggleNamed("code");

/** Apply textColor to the selection with a named slot (schema §3). Toggles off. */
export function toggleTextColor(slot: string) {
  return toggleNamed("textColor", { color: colorSlot(slot) });
}

/** Apply bgColor (highlight) with a named slot. Toggles off. */
export function toggleBgColor(slot: string) {
  return toggleNamed("bgColor", { color: colorSlot(slot) });
}

/** Remove any color mark (textColor/bgColor) from the selection. */
export function clearColor() {
  return (state: EditorState, dispatch?: DispatchFn) => {
    const { tr, selection } = state;
    for (const type of [marks.textColor, marks.bgColor]) if (type) tr.removeMark(selection.from, selection.to, type);
    if (dispatch) dispatch(tr);
    return true;
  };
}

// ---------------------------------------------------------------------------
// Links — sanitize: drop script-bearing schemes (the host re-checks on save).

export function sanitizeHref(href: unknown) {
  const h = String(href || "").trim();
  if (!h) return "";
  if (/^(javascript|vbscript|file):/i.test(h)) return "";
  // data: only for inline images is risky; block for links.
  if (/^data:/i.test(h)) return "";
  return h;
}

/** Normalize user link input for the popover: auto-prefix https:// on a
 * schemeless host (so "example.com/x" is not a broken RELATIVE link), keep
 * anchors/mailto/tel/protocol-relative as-is, and reject dangerous schemes with
 * a message the UI shows inline instead of silently closing. */
export function normalizeLinkInput(raw: string): { href: string; error?: string } {
  const h = String(raw || "").trim();
  if (!h) return { href: "", error: "Enter a URL" };
  if (/^(javascript|vbscript|file|data):/i.test(h)) return { href: "", error: "That link scheme isn't allowed" };
  // Already has a scheme, or is an address on this site: /pricing, ./next, ?page=2, #top.
  if (/^([a-z][a-z0-9+.-]*:|[/.?#])/i.test(h)) return { href: sanitizeHref(h) };
  // Looks like a bare domain/path → default to https.
  return { href: sanitizeHref("https://" + h) };
}

/** The mark `name` at the cursor or in the selection, if any. */
export function activeMark(state: EditorState, name: string): Mark | null {
  const type = marks[name];
  if (!type) return null;
  const { empty, from, to, $from } = state.selection;
  if (empty) return type.isInSet(state.storedMarks || $from.marks()) || null;
  let found: Mark | null = null;
  state.doc.nodesBetween(from, to, (node: PMNode) => {
    found = found || type.isInSet(node.marks) || null;
    return !found;
  });
  return found;
}

/** What a change to `mark` covers: the selection, or with only a cursor the
 * whole run of text that carries the mark there. */
function markedRange(state: EditorState, mark: Mark | null) {
  const { from, to, empty, $from } = state.selection;
  if (!empty) return { from, to };
  if (!mark) return null;
  let start = -1;
  let range: { from: number; to: number } | null = null;
  $from.parent.forEach((child, offset) => {
    const at = $from.start() + offset;
    if (!mark.isInSet(child.marks)) {
      start = -1;
      return;
    }
    if (start < 0) start = at;
    if (start <= from && at + child.nodeSize >= from) range = { from: start, to: at + child.nodeSize };
  });
  return range as { from: number; to: number } | null;
}

/** Put a mark with these attributes on the selection, or on the text at the
 * cursor that already has it. `null` takes the mark off. False when nothing
 * there can have the mark. */
export function setMark(name: string, attrs: Record<string, unknown> | null): Command {
  return (state, dispatch) => {
    const type = marks[name];
    const range = type && markedRange(state, activeMark(state, name));
    if (!type || !range) return false;
    const tr = state.tr.removeMark(range.from, range.to, type);
    if (attrs) tr.addMark(range.from, range.to, type.create(attrs));
    if (attrs && !tr.docChanged) return false;
    if (dispatch) dispatch(tr.scrollIntoView());
    return true;
  };
}

export function setLink(attrs: { href?: unknown; title?: string | null } = {}): Command {
  return (state, dispatch) => {
    const href = sanitizeHref(attrs.href);
    if (!href) return false;
    const title = attrs.title === undefined ? activeLinkMark(state)?.attrs.title : attrs.title;
    return setMark("link", { href, title: title || null })(state, dispatch);
  };
}

export const unsetLink = () => setMark("link", null);

/** The active link mark at the cursor/selection, if any (for toolbar state). */
export const activeLinkMark = (state: EditorState) => activeMark(state, "link");

// ---------------------------------------------------------------------------
// Block type toggles

function blockType(name: string, attrs?: Record<string, unknown>): Command {
  const type = nodes[name];
  return type ? setBlockType(type, attrs) : none;
}
export const setHeading = (level: number) => blockType("heading", { level });
export const setParagraph = () => blockType("paragraph");
export const setCodeBlock = (language: string | null = null) => blockType("code_block", { language });
export const toggleBlockquote = () => (nodes.blockquote ? wrapIn(nodes.blockquote) : none);

// ---------------------------------------------------------------------------
// Alignment: set `align` on every paragraph/heading intersecting the selection.

export function setAlign(align: "left" | "center" | "right" | "justify") {
  return (state: EditorState, dispatch?: DispatchFn) => {
    const { from, to } = state.selection;
    let tr = state.tr;
    let changed = false;
    state.doc.nodesBetween(from, to, (node, pos) => {
      if (node.type === nodes.paragraph || node.type === nodes.heading) {
        if (node.attrs.align !== align) {
          tr = tr.setNodeMarkup(pos, undefined, { ...node.attrs, align });
          changed = true;
        }
      }
    });
    if (!changed) return false;
    if (dispatch) dispatch(tr);
    return true;
  };
}

/** The align of the block holding the selection head (for toolbar state). */
export function currentAlign(state: EditorState): string {
  const { $from } = state.selection;
  for (let d = $from.depth; d > 0; d--) {
    const n = $from.node(d);
    if (n.type === nodes.paragraph || n.type === nodes.heading) return n.attrs.align || "left";
  }
  return "left";
}

// ---------------------------------------------------------------------------
// Lists (bullet / ordered / task). wrapInList works for task_list too: the
// wrapping chain (task_list > task_item) is derived from the content spec.

export const toggleBulletList = () => toggleList(nodes.bullet_list, nodes.list_item);
export const toggleOrderedList = () => toggleList(nodes.ordered_list, nodes.list_item);
export const toggleTaskList = () => toggleList(nodes.task_list, nodes.task_item);

function toggleList(listType?: NodeType, itemType?: NodeType): Command {
  if (!listType || !itemType) return none;
  return (state: EditorState, dispatch?: DispatchFn, view?: EditorView) => {
    const { selection } = state;
    const range = selection.$from.blockRange(selection.$to);
    if (!range) return false;
    let inItem = false;
    for (let d = range.depth; d > 0; d--) {
      if (selection.$from.node(d).type === itemType) {
        inItem = true;
        break;
      }
    }
    if (inItem) return liftListItem(itemType)(state, dispatch, view);
    return wrapInList(listType)(state, dispatch, view);
  };
}

const onItem = (name: string, act: (type: NodeType) => Command) => (nodes[name] ? act(nodes[name]) : none);
export const splitListItemCmd = () => onItem("list_item", splitListItem);
export const splitTaskItemCmd = () => onItem("task_item", splitListItem);
export const liftListItemCmd = () => onItem("list_item", liftListItem);
export const liftTaskItemCmd = () => onItem("task_item", liftListItem);
export const sinkListItemCmd = () => onItem("list_item", sinkListItem);
export const sinkTaskItemCmd = () => onItem("task_item", sinkListItem);

/** Toggle the checked state of the task_item containing the selection. */
export function toggleTaskItem() {
  return (state: EditorState, dispatch?: DispatchFn) => {
    const ctx = findAncestor(state, nodes.task_item);
    if (!ctx) return false;
    const tr = state.tr.setNodeMarkup(ctx.pos, nodes.task_item, {
      checked: !ctx.node.attrs.checked,
    });
    if (dispatch) dispatch(tr);
    return true;
  };
}

/** Flip a task_item's checked attr by DOCUMENT POSITION (click delegation): the
 * checkbox is a contenteditable=false decoration, so a click there does not
 * move the selection into the item — resolve the node at `pos` and toggle IT. */
export function toggleTaskItemAt(pos: number) {
  return (state: EditorState, dispatch?: DispatchFn) => {
    const found = nodeOfTypeAt(state, pos, nodes.task_item);
    if (!found) return false;
    if (dispatch)
      dispatch(state.tr.setNodeMarkup(found.pos, nodes.task_item, { checked: !found.node.attrs.checked }));
    return true;
  };
}

/** Flip a toggle's open attr by DOCUMENT POSITION (click delegation), same
 * rationale as toggleTaskItemAt — the summary click target is non-editable. */
export function toggleOpenAt(pos: number) {
  return (state: EditorState, dispatch?: DispatchFn) => {
    const found = nodeOfTypeAt(state, pos, nodes.toggle);
    if (!found) return false;
    if (dispatch)
      dispatch(state.tr.setNodeMarkup(found.pos, nodes.toggle, { open: !found.node.attrs.open }));
    return true;
  };
}

/** Nearest ancestor of `pos` (inclusive) whose type is `type`, with its start pos. */
function nodeOfTypeAt(state: EditorState, pos: number, type?: NodeType) {
  const clamped = Math.max(0, Math.min(pos, state.doc.content.size));
  const $pos = state.doc.resolve(clamped);
  for (let d = $pos.depth; d >= 0; d--) {
    if ($pos.node(d).type === type) return { node: $pos.node(d), pos: d === 0 ? 0 : $pos.before(d) };
  }
  return null;
}

/** Set the open/closed state of the toggle containing the selection. */
export function setToggleOpen(open: boolean) {
  return (state: EditorState, dispatch?: DispatchFn) => {
    const ctx = findAncestor(state, nodes.toggle);
    if (!ctx) return false;
    const tr = state.tr.setNodeMarkup(ctx.pos, nodes.toggle, { open });
    if (dispatch) dispatch(tr);
    return true;
  };
}

// ---------------------------------------------------------------------------
// Structural inserts — replace an empty paragraph in place, else append after
// the current top-level block. Selection lands in the first editable cell.

/** Where a new block goes: in place of the empty paragraph at the cursor when
 * its parent may hold the block, else after the current top-level block. */
function spotFor(state: EditorState, type: NodeType) {
  const emp = emptyParagraphRange(state);
  if (emp) {
    const $at = state.doc.resolve(emp.start);
    if ($at.parent.canReplaceWith($at.index(), $at.index() + 1, type)) return emp;
  }
  const after = afterTopBlock(state.selection);
  return { start: after, end: after };
}

/** Moves the cursor to a blank paragraph right after the block at pos, there or
 * added, so what is typed next does not replace the block. */
export function cursorAfter(tr: Transaction, pos: number): boolean {
  const $pos = tr.doc.resolve(pos);
  const after = pos + ($pos.nodeAfter?.nodeSize || 0);
  const next = tr.doc.resolve(after).nodeAfter;
  if (!next || next.type !== nodes.paragraph || next.content.size) {
    const index = $pos.index() + 1;
    if (!$pos.parent.canReplaceWith(index, index, nodes.paragraph!)) return false;
    tr.insert(after, nodes.paragraph!.create());
  }
  tr.setSelection(TextSelection.create(tr.doc, after + 1));
  return true;
}

/** Insert a block and put the cursor in it, or after it when it holds none. */
export function insertBlock(node: PMNode): Command {
  return (state, dispatch) => {
    const { start, end } = spotFor(state, node.type);
    const tr = state.tr.replaceWith(start, end, node);
    let text = -1;
    node.descendants((child, pos) => {
      if (text < 0 && child.isTextblock) text = start + 1 + pos + 1;
      return text < 0;
    });
    if (node.isTextblock) text = start + 1;
    if (text >= 0) tr.setSelection(TextSelection.create(tr.doc, text));
    else if (!cursorAfter(tr, start)) tr.setSelection(NodeSelection.create(tr.doc, start));
    if (dispatch) dispatch(tr.scrollIntoView());
    return true;
  };
}

export function deleteBlockAt(pos: number): Command {
  return (state, dispatch) => {
    const node = state.doc.nodeAt(pos);
    if (!node) return false;
    if (dispatch) dispatch(state.tr.delete(pos, pos + node.nodeSize).scrollIntoView());
    return true;
  };
}

/** The command that inserts what `make` builds, or none without the type. */
function insert(name: string, make: (type: NodeType, blank: () => PMNode) => PMNode): Command {
  const type = nodes[name];
  return type ? insertBlock(make(type, () => nodes.paragraph!.create())) : none;
}

export function insertDivider(): Command {
  return (state, dispatch) => {
    const spot = nodes.divider && spotFor(state, nodes.divider);
    if (!spot) return false;
    const tr = state.tr.replaceWith(spot.start, spot.end, [nodes.divider!.create(), nodes.paragraph!.create()]);
    tr.setSelection(TextSelection.near(tr.doc.resolve(firstTextPos(tr.doc, spot.start + 1))));
    if (dispatch) dispatch(tr.scrollIntoView());
    return true;
  };
}

export const insertCallout = (variant = "info") =>
  insert("callout", (type, blank) => type.create({ variant: calloutVariant(variant) }, blank()));

export const insertToggle = () =>
  insert("toggle", (type, blank) =>
    type.create({ open: true }, [nodes.toggle_summary!.create(), nodes.content!.create(null, blank())])
  );

export const insertColumns = (count = 2) =>
  insert("columns", (type, blank) => {
    const n = count === 3 ? 3 : 2;
    return type.create({ count: n }, Array.from({ length: n }, () => nodes.column!.create(null, blank())));
  });

/** Insert an image. If `pos` is given, insert there (used by the upload flow);
 * otherwise replace the empty paragraph at the cursor or append after. */
export function insertImage(
  attrs: { src?: unknown; alt?: string; title?: string | null; width?: number | null } = {},
  pos: number | null = null
): Command {
  return (state, dispatch) => {
    const src = sanitizeSrc(attrs.src);
    if (!src || !nodes.image) return false;
    const node = nodes.image.create({ src, alt: attrs.alt || "", title: attrs.title || null, width: attrs.width || null });
    const spot = pos == null ? spotFor(state, node.type) : { start: pos, end: pos };
    if (dispatch) dispatch(state.tr.replaceWith(spot.start, spot.end, node).scrollIntoView());
    return true;
  };
}

export function sanitizeSrc(src: unknown): string {
  const s = String(src || "").trim();
  if (!s) return "";
  // Block script schemes; allow http(s), data:image/, relative, blob:.
  if (/^(javascript|vbscript|file):/i.test(s)) return "";
  if (/^data:/i.test(s) && !/^data:image\//i.test(s)) return "";
  return s;
}

export const insertTable = (rows = 3, cols = 3) =>
  insert("table", (type, blank) =>
    type.create(
      null,
      Array.from({ length: rows }, (_, r) => {
        const cell = (r === 0 ? nodes.table_header : nodes.table_cell)!;
        return nodes.table_row!.create(null, Array.from({ length: cols }, () => cell.create(null, blank())));
      })
    )
  );

// Re-export the table command set so the keymap/UI can reach them by name.
export {
  addColumnBefore,
  addColumnAfter,
  deleteColumn,
  addRowBefore,
  addRowAfter,
  deleteRow,
  deleteTable,
  mergeCells,
  splitCell,
  toggleHeaderRow,
  toggleHeaderColumn,
  toggleHeaderCell,
} from "prosemirror-tables";

// ---------------------------------------------------------------------------
// Input rules — markdown-style shortcuts.

export function buildInputRules(): InputRule[] {
  const { heading, blockquote, code_block, bullet_list, ordered_list, task_list, divider } = nodes;
  const rules = [
    // # .. ###### → heading
    heading && textblockTypeInputRule(/^(#{1,6})\s$/, heading, (m) => ({ level: m[1].length })),
    // > → blockquote
    blockquote && wrappingInputRule(/^\s*>\s$/, blockquote),
    // ```lang → code_block
    code_block && textblockTypeInputRule(/^```(\w*)$/, code_block, (m) => ({ language: m[1] || null })),
    // - * + → bullet list
    bullet_list && wrappingInputRule(/^\s*[-*+]\s$/, bullet_list),
    // 1. → ordered list (start = the number)
    ordered_list &&
      wrappingInputRule(
        /^(\d+)\.\s$/,
        ordered_list,
        (m) => ({ start: Number(m[1]) }),
        () => true // always join into an adjacent ordered list
      ),
    // [] or [ ] → task list
    task_list && wrappingInputRule(/^\s*(\[\]|\[ \])\s$/, task_list),
    // --- / ___ / *** → divider
    divider && dividerRule(divider),
  ];
  return rules.filter((rule): rule is InputRule => !!rule);
}

function dividerRule(type: NodeType) {
  return new InputRule(/^(---|___|\*\*\*)$/, (state, _match, start) => {
    const $start = state.doc.resolve(start);
    if ($start.parent.type !== nodes.paragraph) return null;
    const pStart = $start.before($start.depth);
    const tr = state.tr.replaceWith(pStart, $start.after($start.depth), [type.create(), nodes.paragraph!.create()]);
    tr.setSelection(TextSelection.near(tr.doc.resolve(firstTextPos(tr.doc, pStart + 1))));
    return tr;
  });
}

/** Shift-Enter: a line break inside the block. */
export function insertBreak(): Command {
  return (state, dispatch) => {
    const type = nodes.hard_break;
    const { $from, $to } = state.selection;
    if (!type || !$from.sameParent($to) || !$from.parent.canReplaceWith($from.index(), $to.indexAfter(), type)) return false;
    if (dispatch) dispatch(state.tr.replaceSelectionWith(type.create()).scrollIntoView());
    return true;
  };
}

/** Text that Enter must not split in two: the "head" line of a block with
 * more blocks under it, such as a toggle's summary, or the "whole" text of
 * one, such as an image's caption. */
const lineOf = (node: PMNode): "head" | "whole" | undefined => node.type.spec.line;

/** Enter in such a line: on to the blocks under it, or past its block. */
export function enterFromLine(): Command {
  return (state, dispatch) => {
    const { $from, empty } = state.selection;
    const line = lineOf($from.parent);
    if (!empty || !line) return false;
    if (line === "head") {
      const holder = $from.node(-1);
      const tr = state.tr;
      if (holder.attrs.open === false) tr.setNodeAttribute($from.before(-1), "open", true);
      const next = Selection.findFrom(tr.doc.resolve($from.after()), 1, true);
      if (dispatch && next) dispatch(tr.setSelection(next).scrollIntoView());
      return true;
    }
    if ($from.parentOffset < $from.parent.content.size) return insertBreak()(state, dispatch);
    const at = $from.indexAfter(-1);
    if (!$from.node(-1).canReplaceWith(at, at, nodes.paragraph!)) return false;
    if (dispatch) {
      const tr = state.tr.insert($from.after(), nodes.paragraph!.create());
      dispatch(tr.setSelection(TextSelection.create(tr.doc, $from.after() + 1)).scrollIntoView());
    }
    return true;
  };
}

/** Backspace at the start of such a line selects its block, so that the next
 * one deletes it. */
export function selectFromLine(): Command {
  return (state, dispatch) => {
    const { $from, empty } = state.selection;
    const line = lineOf($from.parent);
    if (!empty || $from.parentOffset > 0 || !line) return false;
    const pos = $from.before(line === "head" ? -1 : undefined);
    if (dispatch) dispatch(state.tr.setSelection(NodeSelection.create(state.doc, pos)));
    return true;
  };
}

// A no-op command used as a placeholder for incomplete bindings.
export const noop = () => () => false;

/** Tab inside a table: move to the next cell, or — at the last cell — APPEND a
 * row and land in its first cell (Notion/Docs convention). Returns false when
 * not in a table so the outer chain can fall through to list indent. */
export function tabAppendsRow() {
  return (state: EditorState, dispatch?: DispatchFn, view?: EditorView) => {
    if (!isInTable(state)) return false;
    if (pmGoToNextCell(1)(state, dispatch, view)) return true;
    // Last cell: add a row, then step into it.
    if (!dispatch) return true;
    if (!pmAddRowAfter(state, dispatch)) return false;
    // addRowAfter dispatched; move into the new row on the fresh state.
    if (view) pmGoToNextCell(1)(view.state, view.dispatch.bind(view), view);
    return true;
  };
}

export const undoCmd = () => pmUndo;
export const redoCmd = () => pmRedo;

/** Strip ALL marks from the selection (Clear formatting). Leaves block type. */
export function clearFormatting() {
  return (state: EditorState, dispatch?: DispatchFn) => {
    const { from, to, empty } = state.selection;
    if (empty) return false;
    if (dispatch) dispatch(state.tr.removeMark(from, to, null));
    return true;
  };
}

/** Chain a list of commands; first truthy result wins. */
export function chain(...cmds: Array<Command | false | null | undefined>) {
  return chainCommands(...(cmds.filter(Boolean) as Command[]));
}

/** Move the top-level block holding the selection up (-1) or down (+1). The
 * keyboard equivalent of the drag handle (Alt-ArrowUp/Down), so block reorder
 * is reachable without a pointer. */
export function moveBlock(dir: -1 | 1): Command {
  return (state, dispatch) => {
    const { selection, doc } = state;
    const whole = selection instanceof NodeSelection && selection.$from.depth === 0;
    if (selection.$from.depth < 1 && !whole) return false;
    const index = selection.$from.index(0);
    const to = index + dir;
    if (to < 0 || to >= doc.childCount) return false;
    if (!dispatch) return true;
    const blocks: PMNode[] = [];
    doc.forEach((child) => blocks.push(child));
    const [moved] = blocks.splice(index, 1);
    blocks.splice(to, 0, moved);
    // Keep the selection with the moved block: its new start is the sum of
    // the sizes of the blocks now before it.
    let start = 0;
    for (let i = 0; i < to; i++) start += blocks[i].nodeSize;
    const tr = state.tr.replaceWith(0, doc.content.size, blocks);
    tr.setSelection(
      whole ? NodeSelection.create(tr.doc, start) : TextSelection.near(tr.doc.resolve(Math.min(start + 1, tr.doc.content.size)))
    );
    dispatch(tr.scrollIntoView());
    return true;
  };
}
