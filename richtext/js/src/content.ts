// The schema for articles in GoFastr's content format (core/content), made from
// the blocks and marks one app allows: contentui.Set.Catalog on the Go side.
// Node and mark names are richtext-v1's where both have one; content.go spells
// the same names in Go. An app's own block or mark is "app:" and its name.

import { Schema, type AttributeSpec, type DOMOutputSpec, type MarkSpec, type Node as PMNode, type NodeSpec } from "prosemirror-model";
import { tableNodes } from "prosemirror-tables";
import { useSchema, useV1Schema, v1Marks, v1Nodes } from "./schema.ts";
import { sanitizeSrc } from "./commands.ts";

/** One property of a block or mark, as JSON Schema. */
export interface Prop {
  type?: string;
  format?: string;
  enum?: string[];
  default?: unknown;
  minimum?: number;
  maximum?: number;
  minLength?: number;
  maxLength?: number;
  pattern?: string;
  "x-relation"?: string;
}

export interface Fields {
  properties?: Record<string, Prop>;
  required?: string[];
  "x-order"?: string[];
}

export interface MarkInfo {
  name: string;
  label: string;
  own?: boolean;
  fields: Fields;
}

export interface BlockInfo extends MarkInfo {
  text?: boolean;
  blocks?: boolean;
}

export interface Catalog {
  blocks: BlockInfo[];
  marks: MarkInfo[];
}

export const OWN = "app:";

/** What the author may write, while an article is being edited. */
export let catalog: Catalog | null = null;

export function useCatalog(next: Catalog | null) {
  catalog = next;
  if (next) useSchema(contentSchema(next));
  else useV1Schema();
}

const WITH_FORM: Record<string, string> = { image: "image", callout: "callout", code_block: "code" };

/** The block a node type stands for, when its properties are set in a form. */
export function formBlock(type: string): BlockInfo | null {
  const own = type.startsWith(OWN);
  const name = own ? type.slice(OWN.length) : WITH_FORM[type];
  const info = catalog?.blocks.find((b) => b.name === name && !!b.own === own);
  return info && fieldNames(info.fields).length ? info : null;
}

/** The properties in the order the app declared them. */
export function fieldNames(fields: Fields): string[] {
  return fields["x-order"] || Object.keys(fields.properties || {});
}

/** A block that goes inside running text, so also in lists, quotes and cells. */
const prose = (spec: NodeSpec, change: NodeSpec = {}): NodeSpec => ({ ...spec, group: "block prose", ...change });

/** The addresses a page may carry (core-ui/urlsafe); the server checks again. */
export function safeHref(value: unknown): string {
  const href = String(value || "").trim();
  if (!href || /^\/\/|\\|%0[ad]/i.test(href)) return "";
  const scheme = /^([^/?#:]*):/.exec(href);
  return !scheme || /^(https?|mailto|tel)$/i.test(scheme[1]) ? href : "";
}

const CALLOUTS = ["info", "success", "warning", "danger", "neutral"];
// How a richtext-v1 document, pasted here, names two of them.
const V1_CALLOUTS: Record<string, string> = { warn: "warning", note: "neutral" };

const callout: NodeSpec = {
  group: "block",
  content: "block+",
  defining: true,
  attrs: { variant: { default: null }, title: { default: null } },
  parseDOM: [
    {
      tag: "div[data-callout]",
      contentElement: (dom) => inside(dom, ".richtext-callout-body"),
      getAttrs(dom) {
        const given = dom.getAttribute("data-callout") || "";
        const variant = V1_CALLOUTS[given] || given;
        return { variant: CALLOUTS.includes(variant) ? variant : null, title: dom.getAttribute("data-title") };
      },
    },
  ],
  toDOM(node) {
    const given = CALLOUTS.includes(node.attrs.variant) ? node.attrs.variant : ""; // none stays none in a copy
    const title = node.attrs.title || undefined;
    const body: DOMOutputSpec = ["div", { class: "richtext-callout-body" }, 0];
    const attrs = { class: `richtext-callout richtext-callout-${given || "info"}`, "data-callout": given, "data-title": title };
    return title ? ["div", attrs, ["div", { class: "richtext-callout-title", contenteditable: "false" }, title], body] : ["div", attrs, body];
  },
};

const toggle_summary: NodeSpec = { ...v1Nodes.toggle_summary, content: "text*", marks: "" };

const columns: NodeSpec = {
  group: "block",
  content: "column+",
  defining: true,
  isolating: true,
  parseDOM: [{ tag: "div[data-type='richtext-columns']" }],
  toDOM: () => ["div", { "data-type": "richtext-columns", class: "richtext-columns richtext-columns-any" }, 0],
};

const whole = (dom: Element | null, name: string) => Number(dom?.getAttribute(name)) || null;

function inside(dom: HTMLElement | globalThis.Node, selector: string): HTMLElement {
  const el = dom as HTMLElement;
  return el.querySelector(selector) || el.ownerDocument.createElement("div");
}

function imageAttrs(dom: HTMLElement) {
  const all = dom.matches("img") ? [dom] : dom.querySelectorAll("img");
  const img = all.length === 1 ? all[0] : null; // a gallery is read image by image
  const src = sanitizeSrc(img?.getAttribute("src"));
  if (!img || !src || /^blob:/i.test(src)) return false;
  return {
    src,
    alt: img.getAttribute("alt") || null,
    title: img.getAttribute("title"),
    width: whole(img, "width"),
    height: whole(img, "height"),
    href: safeHref(dom.getAttribute("data-href") || img.closest("a[href]")?.getAttribute("href")) || null,
  };
}

const image: NodeSpec = {
  content: "inline*",
  line: "whole",
  isolating: true,
  defining: true,
  attrs: {
    src: { default: "" },
    alt: { default: null },
    title: { default: null },
    width: { default: null },
    height: { default: null },
    href: { default: null },
  },
  parseDOM: [
    { tag: "figure", contentElement: (dom) => inside(dom, "figcaption"), getAttrs: imageAttrs },
    { tag: "img[src]", getAttrs: imageAttrs },
  ],
  toDOM(node) {
    const { src, alt, title, width, height, href } = node.attrs;
    return [
      "figure",
      { class: "richtext-figure", "data-href": href || undefined },
      ["img", { src, alt: alt || "", title: title || undefined, width: width || undefined, height: height || undefined, draggable: "false" }],
      ["figcaption", 0],
    ];
  },
};

const code_block: NodeSpec = {
  ...v1Nodes.code_block,
  attrs: { language: { default: null }, meta: { default: null } },
  parseDOM: [
    {
      tag: "pre",
      preserveWhitespace: "full",
      getAttrs: (dom) => ({ language: dom.getAttribute("data-language"), meta: dom.getAttribute("data-meta") }),
    },
  ],
  toDOM: ({ attrs }) => ["pre", { "data-language": attrs.language || undefined, "data-meta": attrs.meta || undefined }, ["code", 0]],
};

const tables = tableNodes({
  tableGroup: "block prose",
  cellContent: "prose+",
  cellAttributes: {
    align: {
      default: null,
      getFromDOM: (dom) => dom.style.textAlign || null,
      setDOMAttr(value, attrs) {
        if (value) attrs.style = `${attrs.style || ""}text-align: ${value};`;
      },
    },
  },
});

/** The node types of each standard block. A paragraph is always there. */
const STANDARD: Record<string, Record<string, NodeSpec>> = {
  heading: { heading: prose(v1Nodes.heading) },
  quote: { blockquote: prose(v1Nodes.blockquote, { content: "prose+" }) },
  code: { code_block: prose(code_block) },
  divider: { divider: prose(v1Nodes.divider) },
  list: {
    bullet_list: prose(v1Nodes.bullet_list),
    ordered_list: prose(v1Nodes.ordered_list),
    list_item: { ...v1Nodes.list_item, content: "paragraph prose*" },
    task_list: prose(v1Nodes.task_list),
    task_item: { ...v1Nodes.task_item, content: "paragraph prose*" },
  },
  image: { image: prose(image) },
  table: { table: tables.table, table_row: tables.table_row, table_cell: tables.table_cell, table_header: tables.table_header },
  callout: { callout },
  toggle: { toggle: v1Nodes.toggle, toggle_summary, content: v1Nodes.content },
  columns: { columns, column: v1Nodes.column },
};

const PARTS: Record<string, string[]> = { list: ["list_item"], table: ["table_row", "table_cell"], columns: ["column"] };

const plain = (tag: string): MarkSpec => ({ parseDOM: [{ tag }], toDOM: () => [tag, 0] });

const STANDARD_MARKS: Record<string, [string, MarkSpec]> = {
  link: [
    "link",
    {
      ...v1Marks.link,
      parseDOM: [
        {
          tag: "a[href]",
          getAttrs: (dom) => {
            const href = safeHref(dom.getAttribute("href"));
            return href ? { href, title: dom.getAttribute("title") } : false;
          },
        },
      ],
    },
  ],
  bold: ["strong", v1Marks.strong],
  italic: ["em", v1Marks.em],
  underline: ["underline", v1Marks.underline],
  strike: ["strike", v1Marks.strike],
  highlight: ["highlight", plain("mark")],
  subscript: ["subscript", plain("sub")],
  superscript: ["superscript", plain("sup")],
  code: ["code", { parseDOM: v1Marks.code.parseDOM, toDOM: v1Marks.code.toDOM }],
};

function ownAttrs(info: MarkInfo): Record<string, AttributeSpec> {
  return Object.fromEntries(fieldNames(info.fields).map((name) => [name, { default: null }]));
}

function parseOwn(info: MarkInfo, dom: HTMLElement) {
  try {
    const props = JSON.parse(dom.getAttribute("data-props") || "{}");
    return Object.fromEntries(fieldNames(info.fields).map((name) => [name, props[name] ?? null]));
  } catch {
    return null;
  }
}

/** What an author sees of a block's properties: "Sku: mug-01 · Size: large". */
export function describeProps(info: MarkInfo, attrs: Record<string, unknown>): string {
  const required = info.fields.required || [];
  return fieldNames(info.fields)
    .map((name) => {
      const v = attrs[name];
      if (v == null || v === "") return required.includes(name) ? `${propLabel(info, name)} is missing` : "";
      if (typeof v === "boolean") return v ? propLabel(info, name) : "";
      const text = typeof v === "string" ? v : JSON.stringify(v);
      return `${propLabel(info, name)}: ${text.length > 60 ? text.slice(0, 60) + "…" : text}`;
    })
    .filter(Boolean)
    .join(" · ");
}

const LABELS: Record<string, string> = {
  "image.src": "Address",
  "image.alt": "Description, for people who cannot see it",
  "image.href": "Link to",
  "callout.variant": "Kind",
  "code.meta": "Note for the highlighter",
};

export function propLabel(info: MarkInfo, name: string): string {
  const words = name.replace(/[_-]+/g, " ").replace(/([a-z])([A-Z])/g, "$1 $2").toLowerCase();
  return (!info.own && LABELS[`${info.name}.${name}`]) || words.charAt(0).toUpperCase() + words.slice(1);
}

function ownNode(info: BlockInfo): NodeSpec {
  const content = info.text && info.blocks ? "own_text block+" : info.text ? "inline*" : info.blocks ? "block+" : "";
  return {
    group: "block",
    content,
    attrs: ownAttrs(info),
    atom: !content,
    draggable: !content,
    line: content === "inline*" ? "whole" : undefined,
    defining: true,
    isolating: !!content,
    parseDOM: [
      {
        tag: `div[data-richtext-block="${info.name}"]`,
        contentElement: content ? (dom) => inside(dom, ".richtext-own-body") : undefined,
        getAttrs: (dom) => parseOwn(info, dom),
      },
    ],
    toDOM(node) {
      const attrs = { class: "richtext-own", "data-richtext-block": info.name, "data-props": JSON.stringify(node.attrs) };
      const head: DOMOutputSpec = [
        "div",
        { class: "richtext-own-head", contenteditable: "false" },
        ["span", { class: "richtext-own-name" }, info.label],
        ["span", { class: "richtext-own-props" }, describeProps(info, node.attrs)],
      ];
      return content ? ["div", attrs, head, ["div", { class: "richtext-own-body" }, 0]] : ["div", attrs, head];
    },
  };
}

const own_text: NodeSpec = {
  content: "inline*",
  line: "head",
  defining: true,
  parseDOM: [{ tag: "div.richtext-own-text" }],
  toDOM: () => ["div", { class: "richtext-own-text" }, 0],
};

function ownMark(info: MarkInfo): MarkSpec {
  return {
    attrs: ownAttrs(info),
    parseDOM: [{ tag: `span[data-richtext-mark="${info.name}"]`, getAttrs: (dom) => parseOwn(info, dom) }],
    toDOM: (mark) => [
      "span",
      {
        class: "richtext-own-mark",
        "data-richtext-mark": info.name,
        "data-props": JSON.stringify(mark.attrs),
        title: [info.label, describeProps(info, mark.attrs)].filter(Boolean).join(" · "),
      },
      0,
    ],
  };
}

export function contentSchema(catalog: Catalog): Schema {
  const allowed = new Set(catalog.blocks.map((b) => b.name));
  const nodes: Record<string, NodeSpec> = { doc: v1Nodes.doc, paragraph: prose(v1Nodes.paragraph) };
  for (const [name, specs] of Object.entries(STANDARD)) {
    if ([name, ...(PARTS[name] || [])].every((part) => allowed.has(part))) Object.assign(nodes, specs);
  }
  const own = catalog.blocks.filter((b) => b.own);
  for (const info of own) nodes[OWN + info.name] = ownNode(info);
  if (own.some((b) => b.text && b.blocks)) nodes.own_text = own_text;
  Object.assign(nodes, { hard_break: v1Nodes.hard_break, text: v1Nodes.text });

  const marks: Record<string, MarkSpec> = {};
  for (const info of catalog.marks) {
    if (info.own) marks[OWN + info.name] = ownMark(info);
    else if (STANDARD_MARKS[info.name]) marks[STANDARD_MARKS[info.name][0]] = STANDARD_MARKS[info.name][1];
  }
  return new Schema({ nodes, marks });
}

/** Whether `node` holds everything its JSON does. A schema drops an attribute
 * it does not know without a word, and saving would then lose it. */
export function holdsAll(json: any, node: PMNode): boolean {
  const kept = (from: any, to: Record<string, unknown>) =>
    Object.entries(from.attrs || {}).every(([name, v]) => v == null || (to[name] !== undefined && JSON.stringify(to[name]) === JSON.stringify(v)));
  const children: any[] = json.content || [];
  return (
    kept(json, node.attrs) &&
    (json.marks || []).every((m: any) => node.marks.some((mark) => mark.type.name === m.type && kept(m, mark.attrs))) &&
    children.length === node.childCount &&
    children.every((child, i) => holdsAll(child, node.child(i)))
  );
}

/** What the server puts in the mount marker for an article field. */
export interface ContentInit {
  type: "richtext-content";
  doc: unknown;
  catalog: Catalog;
  label: string;
}

export function isContentInit(doc: unknown): doc is ContentInit {
  return !!doc && (doc as ContentInit).type === "richtext-content";
}
