// Editor-side syntax highlighting: a ProseMirror plugin that paints code_block
// nodes using the shared tokenizer (highlight.ts). It recomputes an inline
// DecorationSet whenever the document changes; each token becomes a
// Decoration.inline carrying an `hl-<type>` class that the frame CSS themes.
//
// The tokenizer works on the block's raw text; because code_block content is
// plain text with no marks or nested nodes (schema: `content: "text*"`), a
// string offset `o` inside a block whose node starts at doc position `pos` maps
// to doc position `pos + 1 + o` (the +1 steps past the node's opening token).
// codeTokenRanges() is factored out and pure (doc → ranges) so the coordinate
// math is unit-tested without a DOM.

import { Plugin, PluginKey } from "prosemirror-state";
import type { EditorState, Transaction } from "prosemirror-state";
import { Decoration, DecorationSet } from "prosemirror-view";
import type { Node as PMNode } from "prosemirror-model";
import { tokenize, isSupportedLang } from "./highlight.ts";

export interface CodeRange {
  from: number;
  to: number;
  cls: string;
}

function codeBlockDecorations(node: PMNode, pos: number, out: Decoration[]): void {
  const lang = node.attrs.language as string | null;
  if (!isSupportedLang(lang)) return;
  const text = node.textContent;
  const base = pos + 1;
  for (const t of tokenize(text, lang)) {
    out.push(Decoration.inline(base + t.from, base + t.to, { class: "hl-" + t.type }));
  }
}

/**
 * Walk the doc and return, in document coordinates, one range per highlighted
 * token across every code_block with a supported language. Pure and DOM-free.
 */
export function codeTokenRanges(doc: PMNode): CodeRange[] {
  const ranges: CodeRange[] = [];
  doc.descendants((node: PMNode, pos: number) => {
    if (node.type.name !== "code_block") return true;
    const lang = node.attrs.language as string | null;
    if (isSupportedLang(lang)) {
      const text = node.textContent;
      const base = pos + 1;
      for (const t of tokenize(text, lang)) {
        ranges.push({ from: base + t.from, to: base + t.to, cls: "hl-" + t.type });
      }
    }
    // code_block holds only text; never recurse into it.
    return false;
  });
  return ranges;
}

function buildDecorations(doc: PMNode): DecorationSet {
  const decos: Decoration[] = [];
  doc.descendants((node: PMNode, pos: number) => {
    if (node.type.name !== "code_block") return true;
    codeBlockDecorations(node, pos, decos);
    return false;
  });
  return DecorationSet.create(doc, decos);
}

/**
 * Compute sorted, merged document ranges in `tr.doc` touched by `tr.steps` /
 * `tr.mapping.maps`. Covers ReplaceStep, ReplaceAroundStep (full outer span,
 * including gap), and AttrStep (empty StepMap, carries `pos`).
 */
function changedDocRanges(tr: Transaction): Array<{ from: number; to: number }> {
  const raw: Array<{ from: number; to: number }> = [];
  const docSize = tr.doc.content.size;
  const push = (a: number, b: number) => {
    const from = Math.max(0, Math.min(a, b));
    const to = Math.min(docSize, Math.max(a, b));
    raw.push({ from, to });
  };

  for (let i = 0; i < tr.mapping.maps.length; i++) {
    const map = tr.mapping.maps[i];
    const rest = tr.mapping.slice(i + 1);
    map.forEach((_oldStart, _oldEnd, newStart, newEnd) => {
      push(rest.map(newStart, -1), rest.map(newEnd, 1));
    });
    const step = tr.steps[i] as unknown as { from?: unknown; to?: unknown; pos?: unknown } | undefined;
    if (step) {
      if (typeof step.from === "number" && typeof step.to === "number") {
        // Covers ReplaceAroundStep's full span (e.g. code_block -> paragraph).
        const full = tr.mapping.slice(i);
        push(full.map(step.from, -1), full.map(step.to, 1));
      } else if (typeof step.pos === "number") {
        // AttrStep (e.g. setNodeAttribute("language")) has an empty StepMap.
        push(rest.map(step.pos, -1), rest.map(step.pos + 1, 1));
      }
    }
  }

  if (raw.length <= 1) return raw;
  raw.sort((a, b) => (a.from !== b.from ? a.from - b.from : a.to - b.to));
  const merged: Array<{ from: number; to: number }> = [raw[0]];
  for (let i = 1; i < raw.length; i++) {
    const prev = merged[merged.length - 1];
    const cur = raw[i];
    if (cur.from <= prev.to) {
      if (cur.to > prev.to) prev.to = cur.to;
    } else {
      merged.push(cur);
    }
  }
  return merged;
}

/**
 * Incrementally update the DecorationSet for a document transaction:
 * maps unchanged decorations in O(log D) and re-tokenizes ONLY code_block
 * nodes overlapping the transaction's changed ranges.
 */
export function updateDecorations(old: DecorationSet, tr: Transaction): DecorationSet {
  if (!tr.docChanged) return old;
  let decos = old.map(tr.mapping, tr.doc);
  const ranges = changedDocRanges(tr);
  if (ranges.length === 0) return decos;

  const doc = tr.doc;
  const visited = new Set<number>();
  const toRemove: Decoration[] = [];
  const toAdd: Decoration[] = [];

  for (const r of ranges) {
    // Drop any decorations overlapping the changed span (catches code_block ->
    // paragraph conversions and deletions where no code_block remains).
    const staleInRange = decos.find(r.from, r.to);
    for (let i = 0; i < staleInRange.length; i++) toRemove.push(staleInRange[i]);

    // Walk only nodes overlapping [r.from, r.to] and re-tokenize touched code_blocks.
    doc.nodesBetween(r.from, r.to, (node: PMNode, pos: number) => {
      if (node.type.name !== "code_block") return true;
      if (visited.has(pos)) return false;
      visited.add(pos);
      const blockFrom = pos + 1;
      const blockTo = pos + node.nodeSize - 1;
      const staleInBlock = decos.find(blockFrom, blockTo);
      for (let i = 0; i < staleInBlock.length; i++) toRemove.push(staleInBlock[i]);
      codeBlockDecorations(node, pos, toAdd);
      return false;
    });
  }

  if (toRemove.length > 0) decos = decos.remove(toRemove);
  if (toAdd.length > 0) decos = decos.add(doc, toAdd);
  return decos;
}

const codeHighlightKey = new PluginKey<DecorationSet>("richtext-code-highlight");

export function codeHighlightPlugin(): Plugin {
  return new Plugin<DecorationSet>({
    key: codeHighlightKey,
    state: {
      init: (_config, state) => buildDecorations(state.doc),
      // Map existing decorations and re-tokenize ONLY modified code blocks.
      apply: (tr, old) => updateDecorations(old, tr),
    },
    props: {
      decorations(this: Plugin<DecorationSet>, state: EditorState) {
        return this.getState(state);
      },
    },
  });
}
