// The schema for articles in GoFastr's content format, against articles the
// Go side wrote (article-cases.json, kept current by content_test.go).

// @ts-ignore -- node:test has no declarations without @types/node
import { test as nodeTest } from "node:test";
// @ts-ignore -- node:assert/strict has no declarations without @types/node
import nodeAssert from "node:assert/strict";
// @ts-ignore -- node:fs has no declarations without @types/node
import { readFileSync } from "node:fs";

import type { Node as PMNode } from "prosemirror-model";
import { EditorState, NodeSelection, TextSelection } from "prosemirror-state";
import type { Command } from "prosemirror-state";
import { contentSchema, describeProps, holdsAll, propLabel, safeHref, useCatalog, type Catalog } from "../src/content.ts";
import { problem } from "../src/form.ts";
import { schema, useV1Schema } from "../src/schema.ts";
import { parseMarkdown, serializeMarkdown } from "../src/markdown.ts";
import { withLastParagraph } from "../src/plugins.ts";
import * as cmd from "../src/commands.ts";

const test: (name: string, fn: () => void) => void = nodeTest;
const assert: {
  equal(actual: unknown, expected: unknown, message?: string): void;
  deepEqual(actual: unknown, expected: unknown, message?: string): void;
  ok(value: unknown, message?: string): asserts value;
} = nodeAssert;

const cases: { catalog: Catalog; docs: any[] } = JSON.parse(readFileSync(new URL("../../article-cases.json", import.meta.url), "utf8"));

const without = (...names: string[]): Catalog => ({
  blocks: cases.catalog.blocks.filter((b) => !names.includes(b.name)),
  marks: cases.catalog.marks.filter((m) => !names.includes(m.name)),
});

/** JSON without what every node of the type has anyway. */
function lean(json: any): any {
  const attrs = Object.fromEntries(
    Object.entries(json.attrs || {}).filter(([name, v]) => {
      const normal: Record<string, unknown> = { align: "left", start: 1, colspan: 1, rowspan: 1, checked: false };
      return v != null && normal[name] !== v;
    })
  );
  const out: any = { type: json.type, text: json.text };
  if (Object.keys(attrs).length) out.attrs = attrs;
  if (json.content?.length) out.content = json.content.map(lean);
  if (json.marks?.length) out.marks = json.marks.map(lean).sort((a: any, b: any) => (a.type < b.type ? -1 : 1));
  return JSON.parse(JSON.stringify(out));
}

test("the editor holds every article the server opens, unchanged", () => {
  const s = contentSchema(cases.catalog);
  for (const doc of cases.docs) {
    const node = s.nodeFromJSON(doc);
    node.check();
    assert.ok(holdsAll(doc, node), JSON.stringify(doc));
    assert.deepEqual(lean(node.toJSON()), lean(doc));
  }
});

test("an article with a part the editor would drop is noticed", () => {
  const s = contentSchema(cases.catalog);
  const holds = (block: any) => {
    const doc = { type: "doc", content: [block] };
    return holdsAll(doc, s.nodeFromJSON(doc));
  };
  assert.ok(holds({ type: "app:product_card", attrs: { sku: "a", size: null } }));
  assert.equal(holds({ type: "app:product_card", attrs: { sku: "a", gone: 1 } }), false);
  assert.equal(holds({ type: "paragraph", content: [{ type: "text", text: "a", marks: [{ type: "app:term", attrs: { id: "x", gone: 1 } }] }] }), false);
});

test("the schema has only what the app allows", () => {
  const s = contentSchema(without("table_cell", "callout", "highlight", "term", "product_card"));
  for (const name of ["table", "table_row", "callout", "app:product_card"]) assert.equal(s.nodes[name], undefined, name);
  for (const name of ["highlight", "app:term"]) assert.equal(s.marks[name], undefined, name);
  for (const name of ["paragraph", "hard_break", "bullet_list"]) assert.ok(s.nodes[name], name);
  // Lists, quotes and cells take running text, never a layout block.
  const all = contentSchema(cases.catalog);
  for (const holder of ["blockquote", "table_cell"]) {
    assert.ok(all.nodes[holder].contentMatch.matchType(all.nodes.image), holder);
    for (const block of ["callout", "app:product_card", "columns"]) {
      assert.ok(!all.nodes[holder].contentMatch.matchType(all.nodes[block]), `${holder} in ${block}`);
    }
  }
});

test("Markdown a set has no place for keeps its words", () => {
  useCatalog({ blocks: [], marks: [] });
  const doc = parseMarkdown("# Title\n\n**bold** `code`\n\n```go\na := 1\n```\n\n> quoted\n\n![cup](/i.png)");
  doc!.check();
  assert.equal(doc!.textBetween(0, doc!.content.size, "|"), "Title|bold code|a := 1|quoted");
  useV1Schema();
});

test("an image in a line of Markdown stays, and so do the words around it", () => {
  const doc = parseMarkdown("before ![cup](/i.png) after")!;
  assert.deepEqual(doc.toJSON().content.map((n: any) => n.type), ["paragraph", "image", "paragraph"]);
  const parsed = (md: string) => {
    const read = parseMarkdown(md)!;
    read.check();
    return read.toString();
  };
  // A link or format that runs across the image goes on after it.
  assert.equal(parsed("[a ![x](/i.png) b](/t) c"), 'doc(paragraph(link("a ")), image, paragraph(link(" b"), " c"))');
  assert.equal(
    parsed("**a ![x](/i.png) *b ![y](/j.png) c*** d"),
    'doc(paragraph(strong("a ")), image, paragraph(strong(" "), strong(em("b "))), image, paragraph(strong(em(" c")), " d"))'
  );
  assert.equal(parsed("## a ![x](/i.png) b"), 'doc(heading("a "), image, heading(" b"))');
  assert.equal(
    parsed("| a ![x](/i.png) b |\n|---|\n| ![y](/j.png) |"),
    'doc(table(table_row(table_header(paragraph("a "), image, paragraph(" b"))), table_row(table_cell(image))))'
  );
  // An article's image has a place for the link around it.
  useCatalog(cases.catalog);
  assert.equal(parseMarkdown("[![x](/i.png)](/t)")!.firstChild!.attrs.href, "/t");
  assert.equal(parseMarkdown("![x](/i.png)")!.firstChild!.attrs.href, null);
  useV1Schema();
  assert.equal(parseMarkdown("one\\\ntwo")!.firstChild!.child(1).type.name, "hard_break");
  assert.equal(serializeMarkdown(parseMarkdown("one\\\ntwo")!), "one\\\ntwo");
});

// ---------------------------------------------------------------------------
// Commands

const p = (text = "") => (text ? { type: "paragraph", content: [{ type: "text", text }] } : { type: "paragraph" });

/** Run a command with the cursor at the nth text position after `find`. */
function run(content: any[], at: number | "node", command: Command, select?: number) {
  const doc = schema.nodeFromJSON({ type: "doc", content });
  doc.check();
  const selection = at === "node" ? NodeSelection.create(doc, select || 0) : TextSelection.create(doc, at, select ?? at);
  const state = EditorState.create({ doc, selection });
  let next: EditorState | null = null;
  const did = command(state, (tr) => (next = state.apply(tr)));
  const after = (next || state) as EditorState;
  after.doc.check();
  return { did, state: after, types: after.doc.toJSON().content.map((n: any) => n.type) };
}

test("a block goes in place of an empty paragraph, or after the block at the cursor", () => {
  useCatalog(cases.catalog);
  const card = () => schema.nodes["app:product_card"].create({ sku: "a" });
  // The cursor goes to a blank line below, or the next key would replace the card.
  const below = (content: any[], at: number, want: string[]) => {
    const { state, types } = run(content, at, cmd.insertBlock(card()));
    assert.deepEqual(types, want);
    const { $from } = state.selection;
    assert.equal($from.parent.type.name + $from.parent.content.size, "paragraph0");
    assert.equal(state.doc.child($from.index(0) - 1).type.name, "app:product_card");
  };
  below([p("a"), p(), p("b")], 4, ["paragraph", "app:product_card", "paragraph", "paragraph"]);
  below([p("a"), p("b")], 1, ["paragraph", "app:product_card", "paragraph", "paragraph"]);
  below([p("a"), p()], 1, ["paragraph", "app:product_card", "paragraph"]);
  // A quote takes no cards, so the card goes after it.
  below([{ type: "blockquote", content: [p()] }, p("b")], 2, ["blockquote", "app:product_card", "paragraph", "paragraph"]);
  const faq = run([p()], 1, cmd.insertBlock(schema.nodes["app:faq"].createAndFill()!));
  assert.equal(faq.state.selection.$from.parent.type.name, "own_text");
});

test("Enter leaves a caption or heads for the blocks under a summary", () => {
  const image = { type: "image", attrs: { src: "/i.png" }, content: [{ type: "text", text: "cup" }] };
  const end = run([image], 4, cmd.enterFromLine());
  assert.deepEqual(end.types, ["image", "paragraph"]);
  assert.equal(end.state.selection.$from.parent.type.name, "paragraph");
  const middle = run([image], 2, cmd.enterFromLine());
  assert.equal(middle.state.doc.firstChild!.child(1).type.name, "hard_break");
  const quoted = run([{ type: "blockquote", content: [image, p("next")] }], 5, cmd.enterFromLine());
  assert.equal(quoted.state.doc.firstChild!.childCount, 3);

  const toggle = { type: "toggle", attrs: { open: false }, content: [{ type: "toggle_summary", content: [{ type: "text", text: "More" }] }, { type: "content", content: [p("x")] }] };
  const into = run([toggle], 3, cmd.enterFromLine());
  assert.equal(into.state.selection.$from.parent.textContent, "x");
  assert.equal(into.state.doc.firstChild!.attrs.open, true);
});

test("Backspace at the start of a caption or summary selects the block", () => {
  const selected = (r: { state: EditorState }) => (r.state.selection as NodeSelection).node?.type.name;
  assert.equal(selected(run([p("a"), { type: "image", attrs: { src: "/i.png" } }], 4, cmd.selectFromLine())), "image");
  const faq = { type: "app:faq", content: [{ type: "own_text" }, p("x")] };
  assert.equal(selected(run([p("a"), faq], 5, cmd.selectFromLine())), "app:faq");
  assert.equal(run([p("a")], 1, cmd.selectFromLine()).did, false);
});

test("a selected block moves with Alt and an arrow", () => {
  const card = { type: "app:product_card", attrs: { sku: "a" } };
  const moved = run([p("a"), card, p("b")], "node", cmd.moveBlock(-1), 3);
  assert.deepEqual(moved.types, ["app:product_card", "paragraph", "paragraph"]);
  assert.equal((moved.state.selection as NodeSelection).node.type.name, "app:product_card");
});

test("a link changes from a cursor inside it, and keeps its title", () => {
  const link = (href: string) => ({ type: "text", text: "cups", marks: [{ type: "link", attrs: { href, title: "All" } }, { type: "strong" }] });
  const content = [{ type: "paragraph", content: [{ type: "text", text: "see " }, link("/a"), { type: "text", text: "!" }] }];
  const changed = run(content, 7, cmd.setLink({ href: "/b" })).state.doc.firstChild!;
  const mark = changed.child(1).marks.find((m) => m.type.name === "link")!;
  assert.deepEqual([changed.child(1).text, mark.attrs.href, mark.attrs.title, changed.childCount], ["cups", "/b", "All", 3]);
  assert.equal(run(content, 7, cmd.unsetLink()).state.doc.firstChild!.child(1).marks.length, 1);
  assert.equal(run(content, 2, cmd.setLink({ href: "/b" })).did, false);
  // The same link again counts; text that cannot have one does not.
  assert.equal(run(content, 5, cmd.setLink({ href: "/a" }), 9).did, true);
  const code = [{ type: "code_block", content: [{ type: "text", text: "cups" }] }];
  assert.equal(run(code, 1, cmd.setLink({ href: "/b" }), 5).did, false);
  useCatalog(without("link"));
  assert.equal(run([p("cups")], 1, cmd.setLink({ href: "/b" }), 5).did, false);
  useV1Schema();
});

test("an address on this site stays one", () => {
  for (const href of ["/pricing", "./next", "../up", "?page=2", "#top"]) assert.equal(cmd.normalizeLinkInput(href).href, href);
  assert.equal(cmd.normalizeLinkInput("example.com/a").href, "https://example.com/a");
});

test("pasted links and images have addresses a page may carry", () => {
  for (const href of ["https://x.y", "mailto:a@b.c", "tel:1", "/a", "#a", "a/b:c"]) assert.equal(safeHref(href), href);
  for (const href of ["javascript:alert(1)", "//x.y", "\\\\x", "data:text/html,x", "file:///etc"]) assert.equal(safeHref(href), "");
});

test("a last block with no cursor under it gets a paragraph", () => {
  const state = (content: any[]) => EditorState.create({ doc: schema.nodeFromJSON({ type: "doc", content }) });
  assert.equal(withLastParagraph(state([p("a")])), null);
  assert.equal(withLastParagraph(state([{ type: "divider" }]))!.doc.childCount, 2);
});

test("a block's properties read as words", () => {
  const card = cases.catalog.blocks.find((b) => b.name === "product_card")!;
  assert.equal(describeProps(card, { sku: null, size: "l", on_sale: true, count: 0 }), "Sku is missing · Size: l · Count: 0 · On sale");
  assert.equal(propLabel(card, "onSale"), "On sale");
  assert.equal(propLabel({ name: "image", label: "Image", fields: {} }, "src"), "Address");
  const input = (value: string) => ({ input: null as any, read: () => (value === "{" ? JSON.parse(value) : value) });
  assert.equal(problem(input("x1"), { type: "string", pattern: "^[a-z]+$" }).slice(0, 19), "This does not match");
  assert.equal(problem(input("x"), { type: "string", pattern: "(?P<go>x)" }), "");
  assert.equal(problem(input("{"), {}), "This is not valid JSON.");
  useV1Schema();
});
