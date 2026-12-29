// DOM helpers shared by the editor's floating controls.

import type { Command } from "prosemirror-state";
import type { EditorView } from "prosemirror-view";

// ---------------------------------------------------------------------------
// Tiny DOM helpers

// Attribute bag for el(): class/style/html plus aria-* / data-* / any attribute.
export type ElAttrs = Record<string, unknown>;
export type ElChild = HTMLElement | string | null | undefined;

export function el<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  attrs: ElAttrs | null,
  ...children: ElChild[]
): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  if (attrs) {
    for (const k in attrs) {
      const v = attrs[k];
      if (v == null || v === false) continue;
      if (k === "class") node.className = v as string;
      else if (k === "style" && typeof v === "object") Object.assign(node.style, v);
      else if (k === "html") node.innerHTML = v as string;
      else node.setAttribute(k, v === true ? "" : String(v));
    }
  }
  for (const c of children) {
    if (c == null) continue;
    node.appendChild(typeof c === "string" ? document.createTextNode(c) : c);
  }
  return node;
}

export function icon(svg: string) {
  return el("span", { class: "richtext-ico", html: svg });
}

// Wire a control so it works for BOTH mouse and keyboard. mousedown only
// preventDefault()s (keeping the editor selection/focus — a toolbar button must
// not steal them), and the ACTION runs on `click`. A native <button> fires
// `click` on Enter/Space too, so this is the single path that makes the whole
// toolbar keyboard-operable (WCAG 2.1.1) without double-invoking on mouse.
export function activate(btn: HTMLElement, onPress: () => void) {
  btn.addEventListener("mousedown", (e) => e.preventDefault());
  btn.addEventListener("click", (e) => {
    e.preventDefault();
    onPress();
  });
}

// Apply a ProseMirror COMMAND (state, dispatch, view) => bool to the view.
// Callers holding a factory must invoke it first: run(view, factory()).
// (Guessing factory-vs-command here is impossible — both are functions — and
// the old heuristic double-invoked commands, silently breaking every bubble
// toolbar button and the heading slash items.)
// Where floating overlays attach. Default: the frame's own document.body. The
// trusted in-page mount points this at the scoped wrapper so the overlays stay
// inside the `.gofastr-richtext-trusted` CSS scope (they are position:fixed, so
// layout is unaffected — only style scoping and containment change).
let overlayParentRef: HTMLElement | null = null;
export function setOverlayParent(el: HTMLElement | null) {
  overlayParentRef = el;
}
export function overlayParent(): HTMLElement {
  return overlayParentRef || document.body;
}

export function run(view: EditorView, command: Command) {
  command(view.state, view.dispatch.bind(view), view);
  view.focus();
}

/** Anchor rectangle edges used to place a floating overlay. */
export interface PlaceCoords {
  left: number;
  top: number;
  bottom: number;
}

// Position a fixed-position overlay at coords, clamping to the viewport.
export function place(elNode: HTMLElement, { left, top, bottom }: PlaceCoords, prefer = "below", gap = 6) {
  const vw = window.innerWidth;
  const vh = window.innerHeight;
  const r = elNode.getBoundingClientRect();
  let x = left - r.width / 2;
  x = Math.max(8, Math.min(x, vw - r.width - 8));
  let y = prefer === "below" ? bottom + gap : top - r.height - gap;
  if (y + r.height > vh - 8) y = top - r.height - gap;
  if (y < 8) y = bottom + gap;
  elNode.style.left = `${Math.round(x)}px`;
  elNode.style.top = `${Math.round(y)}px`;
}

// Overlay-visibility hook: the editor entry registers its resize reporter here.
// Overlays (slash menu, bubble, link editor) are position:fixed INSIDE the
// sandboxed frame, and the frame is autosized to the document content — so an
// overlay opening near the bottom would be clipped at the iframe edge unless
// the frame grows to fit it. Every overlay open/close/reposition calls this so
// the host re-measures (content height ∪ overlay extent) and resizes the frame.
let onOverlayChangedRef: (() => void) | null = null;
export function setOverlayChangedHook(fn: (() => void) | null) {
  onOverlayChangedRef = fn;
}
export function notifyOverlayChanged() {
  if (onOverlayChangedRef) onOverlayChangedRef();
}

