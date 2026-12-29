// The small form for a block's or mark's properties, made from the JSON
// Schema of its fields. The sandbox has no allow-forms, so there is no <form>
// element: Apply checks each input and hands the values over.

import { NodeSelection, Plugin, PluginKey } from "prosemirror-state";
import type { EditorView } from "prosemirror-view";
import { catalog, fieldNames, formBlock, propLabel, type BlockInfo, type MarkInfo, type Prop } from "./content.ts";
import * as cmd from "./commands.ts";
import { nodes } from "./schema.ts";
import { activate, el, notifyOverlayChanged, overlayParent, place, run, type PlaceCoords } from "./dom.ts";

type Values = Record<string, unknown>;

interface FormOptions {
  title: string;
  action: string;
  info: MarkInfo;
  values: Values;
  anchor: PlaceCoords;
  onApply: (values: Values) => void;
  onRemove?: () => void;
}

// Set by the editor entry while uploads are allowed.
let pickImageRef: ((done: (url: string) => void) => void) | null = null;
export function setFormUpload(pick: ((done: (url: string) => void) => void) | null) {
  pickImageRef = pick;
}

let closeOpen: (() => void) | null = null;
export function closeForm() {
  closeOpen?.();
}

interface Control {
  input: HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement;
  /** The value to store, null for none. Throws on text that is not one. */
  read: () => unknown;
}

const pad = (n: number) => String(n).padStart(2, "0");

/** An RFC 3339 time as a datetime-local input shows it. */
function localTime(value: unknown): string {
  const d = new Date(String(value));
  if (isNaN(d.getTime())) return "";
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

export function buildControl(prop: Prop, required: boolean, value: unknown): Control {
  const attrs = { class: "richtext-form-input", required };
  const hint = prop.default != null ? `Default: ${prop.default}` : undefined;
  if (prop.enum) {
    const input = el("select", attrs);
    if (!required || value == null) input.append(el("option", { value: "" }, hint || (required ? "Choose…" : "None")));
    for (const v of prop.enum) input.append(el("option", { value: v }, v));
    input.value = value == null ? "" : String(value);
    return { input, read: () => input.value || null };
  }
  if (prop.type === "boolean") {
    const input = el("input", { type: "checkbox", class: "richtext-form-check" });
    const normal = prop.default === true;
    input.checked = value == null ? normal : value === true;
    return { input, read: () => (input.checked === normal && !required ? null : input.checked) };
  }
  if (prop.type === "integer" || prop.type === "number") {
    const input = el("input", { ...attrs, type: "number", step: prop.type === "integer" ? 1 : "any", min: prop.minimum, max: prop.maximum, placeholder: hint });
    input.value = value == null ? "" : String(value);
    return { input, read: () => (input.value === "" ? null : Number(input.value)) };
  }
  if (!prop.type || prop.format === "textarea") {
    const json = !prop.type;
    const input = el("textarea", { ...attrs, rows: 4, minlength: prop.minLength, maxlength: prop.maxLength, placeholder: json ? "JSON" : hint });
    input.value = value == null ? "" : json ? JSON.stringify(value, null, 2) : String(value);
    return { input, read: () => (input.value.trim() === "" ? null : json ? JSON.parse(input.value) : input.value) };
  }
  if (prop.format === "date" || prop.format === "date-time") {
    const day = prop.format === "date";
    const input = el("input", { ...attrs, type: day ? "date" : "datetime-local", step: day ? undefined : 1 });
    input.value = value == null ? "" : day ? String(value) : localTime(value);
    return { input, read: () => (!input.value ? null : day ? input.value : new Date(input.value).toISOString().replace(".000", "")) };
  }
  const input = el("input", {
    ...attrs,
    type: "text",
    minlength: prop.minLength,
    maxlength: prop.maxLength,
    placeholder: hint || (prop.format === "relation" ? `The id of one of ${prop["x-relation"]}` : prop.format === "uri" ? "https://… or /…" : undefined),
  });
  input.value = value == null ? "" : String(value);
  return { input, read: () => input.value.trim() || null };
}

/** Why the control's value cannot be stored, "" when it can. */
export function problem(control: Control, prop: Prop): string {
  let value: unknown;
  try {
    value = control.read();
  } catch {
    return "This is not valid JSON.";
  }
  if (typeof value === "string" && prop.pattern) {
    try {
      if (!new RegExp(prop.pattern, "u").test(value)) return `This does not match ${prop.pattern}`;
    } catch {
      // A pattern only Go can read; the server checks it.
    }
  }
  return "";
}

function openForm(view: EditorView, opts: FormOptions) {
  closeForm();
  const props = opts.info.fields.properties || {};
  const required = opts.info.fields.required || [];
  const root = el("div", { class: "richtext-form", role: "dialog", "aria-label": opts.title }, el("div", { class: "richtext-form-title" }, opts.title));
  const changed = new Set<string>();
  const controls = fieldNames(opts.info.fields).map((name) => {
    const prop = props[name] || {};
    const control = buildControl(prop, required.includes(name), opts.values[name]);
    const { input } = control;
    const label = propLabel(opts.info, name) + (required.includes(name) ? " *" : "");
    const check = input instanceof HTMLInputElement && input.type === "checkbox";
    const row = el("label", { class: "richtext-form-field" + (check ? " is-check" : "") });
    row.append(...(check ? [input, el("span", null, label)] : [el("span", null, label), input]));
    root.append(row);
    if (pickImageRef && (prop.format === "uri" || (opts.info.name === "image" && !opts.info.own && name === "src"))) {
      const upload = el("button", { type: "button", class: "richtext-link-apply is-quiet" }, "Upload image");
      activate(upload, () =>
        pickImageRef?.((url) => {
          input.value = url;
          input.dispatchEvent(new Event("input"));
        })
      );
      root.append(upload);
    }
    const onInput = () => {
      changed.add(name);
      input.setCustomValidity("");
    };
    input.addEventListener("input", onInput);
    input.addEventListener("change", onInput);
    return { name, prop, ...control };
  });

  const close = () => {
    closeOpen = null;
    document.removeEventListener("pointerdown", onPointer, true);
    root.remove();
    notifyOverlayChanged();
  };
  const onPointer = (e: PointerEvent) => {
    if (!changed.size && !root.contains(e.target as globalThis.Node)) close();
  };
  // A value nobody touched stays as it is. One the block needs and does not
  // have is stored as the form shows it, such as an unchecked box.
  const applies = (name: string) => changed.has(name) || (required.includes(name) && opts.values[name] == null);
  const apply = () => {
    for (const c of controls) {
      c.input.setCustomValidity(applies(c.name) ? problem(c, c.prop) : "");
      if (!c.input.reportValidity()) return;
    }
    close();
    opts.onApply(Object.fromEntries(controls.filter((c) => applies(c.name)).map((c) => [c.name, c.read()])));
    view.focus();
  };
  const button = (label: string, look: string, press: () => void) => {
    const b = el("button", { type: "button", class: look }, label);
    activate(b, press);
    return b;
  };
  const leave = () => {
    close();
    view.focus();
  };
  const actions = el("div", { class: "richtext-form-actions" });
  if (opts.onRemove) {
    actions.append(
      button("Remove", "richtext-link-remove", () => {
        close();
        opts.onRemove!();
      })
    );
  }
  actions.append(button("Cancel", "richtext-link-apply is-quiet", leave), button(opts.action, "richtext-link-apply", apply));
  root.append(actions);
  root.addEventListener("keydown", (e) => {
    if (e.key === "Escape") {
      e.preventDefault();
      leave();
    } else if (e.key === "Enter" && !e.isComposing && e.target instanceof HTMLInputElement) {
      e.preventDefault();
      apply();
    }
  });

  overlayParent().append(root);
  closeOpen = close;
  document.addEventListener("pointerdown", onPointer, true);
  place(root, opts.anchor, "below", 8);
  notifyOverlayChanged();
  controls[0]?.input.focus();
}

/** Insert a block, asking first for the properties it cannot do without. */
export function insertWithForm(view: EditorView, info: BlockInfo, typeName: string) {
  const type = nodes[typeName];
  if (!type) return;
  const add = (values: Values) => {
    const node = type.createAndFill(values);
    if (node) run(view, cmd.insertBlock(node));
  };
  if (!(info.fields.required || []).length) return add({});
  openForm(view, { title: info.label, action: "Insert", info, values: {}, anchor: view.coordsAtPos(view.state.selection.from), onApply: add });
}

// The block whose form is open, followed through edits made meanwhile.
const targetKey = new PluginKey<number | null>("richtext-form");

export function editBlock(view: EditorView, pos: number) {
  const node = view.state.doc.nodeAt(pos);
  const info = node && formBlock(node.type.name);
  const dom = view.nodeDOM(pos);
  if (!node || !info || !(dom instanceof HTMLElement)) return;
  view.dispatch(view.state.tr.setMeta(targetKey, pos));
  const box = dom.getBoundingClientRect();
  openForm(view, {
    title: info.label,
    action: "Update",
    info,
    values: node.attrs,
    anchor: { left: box.left + box.width / 2, top: box.top, bottom: Math.min(box.bottom, box.top + 160) },
    onApply(values) {
      const at = targetKey.getState(view.state);
      const now = at == null ? null : view.state.doc.nodeAt(at);
      if (at == null || now?.type !== node.type) return;
      const { selection, tr } = view.state;
      for (const [name, value] of Object.entries(values)) tr.setNodeAttribute(at, name, value);
      if (selection instanceof NodeSelection && selection.from === at) tr.setSelection(NodeSelection.create(tr.doc, at));
      view.dispatch(tr);
    },
  });
}

/** Press an own mark's button: on or off, or its form when it has fields. */
export function pressMark(view: EditorView, info: MarkInfo, name: string, anchor: HTMLElement) {
  if (!fieldNames(info.fields).length) return run(view, cmd.toggleNamed(name));
  const current = cmd.activeMark(view.state, name);
  if (view.state.selection.empty && !current) return;
  const box = anchor.getBoundingClientRect();
  openForm(view, {
    title: info.label,
    action: current ? "Update" : "Apply",
    info,
    values: current ? current.attrs : {},
    anchor: { left: box.left + box.width / 2, top: box.top, bottom: box.bottom },
    onApply: (values) => run(view, cmd.setMark(name, { ...current?.attrs, ...values })),
    onRemove: current ? () => run(view, cmd.setMark(name, null)) : undefined,
  });
}

/** Selecting a block by its head or picture, and opening its form with a
 * double click or Enter. */
export function blockFormPlugin() {
  const onHead = (view: EditorView, pos: number, event: MouseEvent) => {
    const target = event.target as Element;
    const part = target.closest?.(".richtext-own-head, .richtext-figure > img, .richtext-callout-title");
    return !!part && part.parentElement === view.nodeDOM(pos);
  };
  return new Plugin<number | null>({
    key: targetKey,
    state: {
      init: () => null,
      apply(tr, pos) {
        const set = tr.getMeta(targetKey);
        return set !== undefined ? set : pos == null ? null : tr.mapping.map(pos);
      },
    },
    view: () => ({ destroy: closeForm }),
    props: {
      handleClickOn(view, _pos, _node, nodePos, event) {
        if (!onHead(view, nodePos, event)) return false;
        view.dispatch(view.state.tr.setSelection(NodeSelection.create(view.state.doc, nodePos)));
        return true;
      },
      handleDoubleClickOn(view, _pos, node, nodePos, event) {
        if (!view.editable || !formBlock(node.type.name) || !onHead(view, nodePos, event)) return false;
        editBlock(view, nodePos);
        return true;
      },
      handleTextInput(view, _from, _to, text) {
        const { selection, tr } = view.state;
        if (!catalog || !(selection instanceof NodeSelection) || !selection.node.isBlock) return false;
        if (cmd.cursorAfter(tr, selection.from)) view.dispatch(tr.insertText(text).scrollIntoView());
        return true;
      },
      handleKeyDown(view, event) {
        const { selection } = view.state;
        if (event.key !== "Enter" || !(selection instanceof NodeSelection) || !formBlock(selection.node.type.name)) return false;
        editBlock(view, selection.from);
        return true;
      },
    },
  });
}
