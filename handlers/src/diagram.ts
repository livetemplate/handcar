// Comments on one part of a mermaid diagram: a box, an arrow, a group, a
// participant or a message. A tap on a part sends its name and the source line
// that draws it, so the comment is a phrase comment like any other: the server
// and the agent need to know nothing about diagrams.
//
//   <div lvt-x:diagram="selectDiagramPart"> … <div data-from="4" data-to="9">
//     <div class="md-mermaid" lvt-ignore><svg>…</svg></div>
//
// The parts are read from the names mermaid gives its SVG elements. That is
// its internal format: TestE2E_DiagramParts holds it for the bundled version.
// A part that cannot be read is no part, and a tap on it selects the whole
// diagram, as a tap on its background does.
import type { DeclarativeHandler, ElementContext } from "@livetemplate/client";

export interface DiagramPart {
  /** What the comment quotes: "Database", "Web → Database: reads". */
  text: string;
  /** Index of its line in the definition, or -1 when that is not certain. */
  line: number;
  /** Every element that shows it. */
  els: Element[];
}

const MAX_TEXT = 200;

const clean = (s: string | null | undefined): string => {
  const t = (s ?? "").replace(/\s+/g, " ").trim();
  return t.length > MAX_TEXT ? t.slice(0, MAX_TEXT - 1) + "…" : t;
};

// Does id stand at pos in line as a name of its own, not inside a longer one?
// A name can hold single dashes (api-gw), and arrows start with two.
function isWordAt(line: string, id: string, pos: number): boolean {
  const before = line[pos - 1] ?? " ";
  const after = line[pos + id.length] ?? " ";
  if (/\w/.test(before) || /\w/.test(after)) return false;
  if (before === "-" && /\w/.test(line[pos - 2] ?? " ")) return false;
  return !(after === "-" && /\w/.test(line[pos + id.length + 1] ?? " "));
}

function wordsAt(line: string, id: string): number[] {
  const out: number[] = [];
  if (!id) return out;
  for (let i = line.indexOf(id); i >= 0; i = line.indexOf(id, i + 1)) {
    if (isWordAt(line, id, i)) out.push(i);
  }
  return out;
}

// The line without what is only text in it: a comment, and the labels in
// quotes, brackets and pipes. "X[Web page]" does not mention a node Web.
function bare(line: string): string {
  if (/^\s*%%/.test(line)) return "";
  let out = line.replace(/"[^"]*"/g, " ");
  for (let prev = ""; prev !== out; ) {
    prev = out;
    out = out.replace(/\[[^[\]]*\]|\([^()]*\)|\{[^{}]*\}/g, " ");
  }
  return out.replace(/\|[^|]*\|/g, " ");
}

// The line a box is on: where it gets its label, else where its name first is.
function nodeLine(lines: string[], id: string): number {
  const defines = lines.findIndex((l) => {
    if (/^\s*%%/.test(l)) return false;
    if (/^\s*(participant|actor|class|state|service|subgraph)\b/.test(l) && wordsAt(l, id).length > 0) return true;
    return wordsAt(l, id).some((p) => /^\s*(\[|\(|\{|>|@\{)/.test(l.slice(p + id.length)));
  });
  return defines >= 0 ? defines : lines.findIndex((l) => wordsAt(bare(l), id).length > 0);
}

// The lines that join from to to, with no other known name between the two.
function joinLines(lines: string[], from: string, to: string, ids: string[]): number[] {
  const out: number[] = [];
  lines.forEach((l, i) => {
    const b = bare(l).split(/:(?!::)/)[0];
    if (/^\s*(participant|actor|note|subgraph|class\s|style|click|linkStyle)\b/i.test(b)) return;
    const others = ids.filter((id) => id !== from && id !== to);
    const joined = (x: string, y: string) =>
      wordsAt(b, x).some((p) =>
        wordsAt(b, y).some((q) => {
          const between = b.slice(p + x.length, q);
          if (q <= p || !/[-=~.]/.test(between)) return false;
          return between.includes("&") || !others.some((id) => wordsAt(between, id).length > 0);
        })
      );
    if (joined(from, to) || (from !== to && joined(to, from))) out.push(i);
  });
  return out;
}

// parts reads the SVG that mermaid drew of definition.
export function diagramParts(svg: Element, definition: string): DiagramPart[] {
  const lines = definition.split("\n");
  const prefix = svg.id + "-";
  const out: DiagramPart[] = [];
  const names = new Map<string, string>(); // a box's name in the source → its label
  const keys = new Map<string, string>(); // its name inside an arrow's id → its name

  const box = (el: Element, id: string, label: string, key = id): void => {
    const text = clean(label) || id;
    names.set(id, text);
    keys.set(key, id);
    out.push({ text, line: nodeLine(lines, id), els: [el] });
  };

  for (const el of svg.querySelectorAll("g.node[id], g.architecture-service[id]")) {
    const raw = el.id.startsWith(prefix) ? el.id.slice(prefix.length) : el.id;
    const m = /^(?:flowchart|state|classId)-(.+)-\d+$/.exec(raw);
    const entity = /^entity-(.+)-\d+$/.exec(raw);
    if (entity) box(el, entity[1], entity[1], raw);
    else if (m && /^root_(start|end)$/.test(m[1])) continue;
    else if (m && raw.startsWith("classId-")) box(el, m[1], m[1]);
    else box(el, m ? m[1] : raw.replace(/^service-/, ""), el.textContent ?? "");
  }
  for (const el of svg.querySelectorAll("g.cluster[id]")) {
    const id = el.id.startsWith(prefix) ? el.id.slice(prefix.length) : el.id;
    const label = clean(el.textContent) || id;
    let line = nodeLine(lines, id);
    if (line < 0) line = lines.findIndex((l) => /^\s*subgraph\b/.test(l) && l.includes(label));
    out.push({ text: label, line, els: [el] });
  }
  for (const el of svg.querySelectorAll('g[data-et="participant"][data-id]')) {
    const id = el.getAttribute("data-id")!;
    box(el, id, el.textContent ?? "");
    out[out.length - 1].els.push(...svg.querySelectorAll(`[data-et="life-line"][data-id="${CSS.escape(id)}"]`));
  }

  // Arrows. The n-th arrow between two boxes is on the n-th line that joins them.
  const seen = new Map<string, DiagramPart[]>();
  const arrow = (els: Element[], from: string, to: string, label: string): void => {
    const name = (id: string) => names.get(id) ?? id;
    const text = clean(`${name(from)} → ${name(to)}${label ? ": " + label : ""}`);
    const part = { text, line: -1, els };
    const pair = from + "\n" + to;
    seen.set(pair, [...(seen.get(pair) ?? []), part]);
    out.push(part);
  };
  const edges = [...svg.querySelectorAll('[data-et="edge"][data-id]')];
  const labelOf = (id: string) => svg.querySelector(`g.label[data-id="${CSS.escape(id)}"]`);
  // A state diagram only numbers its arrows, in the order of the source.
  const numbered = edges.filter((e) => /^edge\d+$/.test(e.getAttribute("data-id")!));
  const transitions = lines
    .map((l, line) => ({ m: /^\s*(\[\*\]|[\w.-]+?)\s*-->\s*(\[\*\]|[\w.-]+)/.exec(l), line }))
    .filter((t) => t.m);
  for (const el of edges) {
    const id = el.getAttribute("data-id")!;
    const label = labelOf(id);
    const els = label ? [el, label] : [el];
    const text = clean(label?.textContent);
    const n = numbered.indexOf(el);
    if (n >= 0) {
      if (numbered.length !== transitions.length) continue;
      const { m, line } = transitions[n];
      arrow(els, m![1], m![2], text);
      out[out.length - 1].line = line;
      continue;
    }
    const middle = id.replace(/^(L|id)_/, "").replace(/_\d+$/, "");
    const pairs = [...keys.keys()].filter((k) => middle.startsWith(k + "_") && keys.has(middle.slice(k.length + 1)));
    if (pairs.length !== 1) continue; // names with "_" can read in two ways
    arrow(els, keys.get(pairs[0])!, keys.get(middle.slice(pairs[0].length + 1))!, text);
  }
  const messages = [...svg.querySelectorAll('[data-et="message"][data-from][data-to]')];
  const texts = [...svg.querySelectorAll(".messageText")];
  messages.forEach((el, i) => {
    const shown = texts.length === messages.length ? texts[i] : null;
    arrow(shown ? [el, shown] : [el], el.getAttribute("data-from")!, el.getAttribute("data-to")!, clean(shown?.textContent));
  });
  for (const [pair, parts] of seen) {
    const [from, to] = pair.split("\n");
    let on = joinLines(lines, from, to, [...names.keys()]);
    if (seen.has(to + "\n" + from) && from !== to) {
      // Both directions exist: only the lines that name from first.
      on = on.filter((i) => (wordsAt(bare(lines[i]), from)[0] ?? 0) < (wordsAt(bare(lines[i]), to)[0] ?? -1));
    }
    parts.forEach((p, i) => {
      if (p.line < 0 && (on.length === parts.length || on.length === 1)) p.line = on[on.length === 1 ? 0 : i];
    });
  }
  return out;
}

const drawn = new WeakMap<Element, DiagramPart[]>(); // .md-mermaid → its parts
export const DRAWN = "handcar:diagram-drawn";

// An arrow is too thin for a finger, so each gets a wide line on top that
// shows nothing and takes the tap.
function widen(el: Element): Element {
  const hit = el.cloneNode(false) as Element;
  for (const a of ["id", "data-et", "data-id", "marker-start", "marker-end", "style", "stroke-dasharray"]) hit.removeAttribute(a);
  hit.setAttribute("class", "dg-hit");
  el.after(hit);
  return hit;
}

// noteDrawn reads the parts of a diagram that was just drawn in box.
export function noteDrawn(box: Element, definition: string): void {
  const svg = box.querySelector("svg");
  if (!svg) return;
  const parts = diagramParts(svg, definition);
  for (const p of parts) {
    for (const el of [...p.els]) {
      el.classList.add("dg-part");
      if (/^(path|line)$/i.test(el.tagName) && el.getAttribute("data-et") !== "life-line") p.els.push(widen(el));
    }
  }
  drawn.set(box, parts);
  box.dispatchEvent(new CustomEvent(DRAWN, { bubbles: true }));
}

// The block a diagram is in, with its lines when they are the definition's: a
// diagram inside a list item shares its block with other text.
function blockOf(box: Element): { from: number; to: number; own: boolean } | null {
  const block = box.closest("[data-from][data-to]");
  const from = Number(block?.getAttribute("data-from"));
  const to = Number(block?.getAttribute("data-to"));
  if (!(from >= 1) || !(to >= from)) return null;
  return { from, to, own: block!.children.length === 1 && block!.firstElementChild === box };
}

// mark shows on the drawing which parts have an open comment and which one is
// being commented on. The server says so outside the drawing, which it must
// not touch (lvt-ignore).
function mark(host: Element): void {
  for (const box of host.querySelectorAll(".md-mermaid")) {
    const parts = drawn.get(box);
    if (!parts) continue;
    const block = box.closest("[data-diagram-marks]");
    let on: string[] = [];
    try {
      on = JSON.parse(block?.getAttribute("data-diagram-marks") || "[]");
    } catch {
      // no marks
    }
    const picked = block?.getAttribute("data-diagram-picked") ?? "";
    for (const p of parts) {
      for (const el of p.els) {
        el.classList.toggle("dg-commented", on.includes(p.text));
        el.classList.toggle("dg-picked", picked !== "" && picked === p.text);
      }
    }
  }
}

const sends = new WeakMap<Element, ElementContext>(); // the latest context, after a reconnect too

export const diagramHandler: DeclarativeHandler = {
  attribute: "lvt-x:diagram",
  needsServerChannel: true,
  onElementAdded: (host, ctx) => {
    host.addEventListener(DRAWN, () => mark(host), { signal: ctx.signal });
    // Before the block's own click, which selects the whole diagram.
    host.addEventListener(
      "click",
      (e) => {
        const target = e.target as Element | null;
        const box = target?.closest?.(".md-mermaid");
        const parts = box && drawn.get(box);
        const sel = window.getSelection();
        if (!parts || (sel && !sel.isCollapsed)) return; // a drag over a label is a selection
        const part = parts.find((p) => p.els.some((el) => el.contains(target)) );
        const block = blockOf(box);
        if (!part || !block) return;
        e.stopPropagation();
        const line = block.own && part.line >= 0 && block.from + part.line <= block.to ? block.from + part.line : 0;
        const now = sends.get(host) ?? ctx;
        now.send?.({ action: now.value, data: { from: line || block.from, to: line || block.to, text: part.text } });
      },
      { capture: true, signal: ctx.signal }
    );
  },
  onElement: (host, ctx) => {
    sends.set(host, ctx);
    mark(host);
  },
};
