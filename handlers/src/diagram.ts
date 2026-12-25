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

const isWord = (c: string | undefined): boolean => c !== undefined && /[\p{L}\p{N}\p{M}\p{Cs}_]/u.test(c);

type Kind = "flow" | "sequence" | "state" | "class" | "entity" | "other";

function kindOf(lines: string[]): Kind {
  let front = false;
  for (const [i, raw] of lines.entries()) {
    const l = raw.trim();
    if (l === "---" && (i === 0 || front)) {
      front = !front;
      continue;
    }
    if (front || l === "" || l.startsWith("%%")) continue;
    if (/^(graph|flowchart)\b/.test(l)) return "flow";
    if (/^sequenceDiagram\b/.test(l)) return "sequence";
    if (/^stateDiagram\b/.test(l)) return "state";
    if (/^classDiagram\b/.test(l)) return "class";
    if (/^erDiagram\b/.test(l)) return "entity";
    return "other";
  }
  return "other";
}

// The labels of a flowchart line, blanked: what quotes, brackets and pipes
// hold, and the text in "A -- text --> B". The opening bracket stays, so that a
// name with a label can be told from one without. "X[Web page]" has no box Web.
function blankLabels(line: string): string {
  let out = "";
  let depth = 0;
  let quote = false;
  let pipe = false;
  for (const c of line) {
    const inside = quote || pipe || depth > 0;
    if (c === '"') quote = !quote;
    else if (!quote && c === "|" && depth === 0) pipe = !pipe;
    else if (!quote && !pipe && "[({".includes(c)) depth++;
    else if (!quote && !pipe && "])}".includes(c)) depth = Math.max(0, depth - 1);
    else {
      out += inside ? " ".repeat(c.length) : c;
      continue;
    }
    out += !inside && "[({".includes(c) ? c : " ";
  }
  return out.replace(/((?:^|[^-])--|(?:^|[^=])==|-\.)(\s+\S.*?)(?=\s(?:--|==|\.-))/g, (_, a: string, text: string) => a + " ".repeat(text.length));
}

// Lines of a definition as its kind reads them. What is only text, a style or
// a member of a class is blank, so that a name in it is not taken for a box.
class Source {
  readonly kind: Kind;
  readonly names: string[]; // every line, with only the names and arrows left

  constructor(
    readonly lines: string[],
    readonly ids: string[]
  ) {
    this.kind = kindOf(lines);
    let body = false; // inside the braces of a class or an entity
    this.names = lines.map((l) => {
      if (/^\s*%%/.test(l)) return "";
      switch (this.kind) {
        case "sequence":
          if (/^\s*(note|activate|deactivate|destroy|loop|alt|else|opt|par|and|critical|option|break|rect|box|end|links?|title|autonumber)\b/i.test(l)) return "";
          return l.split(":")[0];
        case "class":
        case "entity": {
          const was = body;
          if (/^\s*namespace\b/.test(l)) return "";
          if (/\{\s*$/.test(l) && !/--|\.\./.test(l)) body = true;
          else if (/^\s*\}/.test(l)) body = false;
          if (was || /^\s*(note|style|classDef|cssClass|click|link|callback|direction|<<)/.test(l)) return "";
          return l.split(":")[0].replace(/"[^"]*"/g, (q) => " ".repeat(q.length));
        }
        case "state":
          if (/^\s*(note|end note|classDef|class|direction|style)\b/.test(l)) return "";
          return l.split(":")[0].replace(/"[^"]*"/g, (q) => " ".repeat(q.length));
        default:
          if (/^\s*(classDef|class|style|linkStyle|click|direction|accTitle|accDescr|subgraph|end)\b/.test(l)) return "";
          return blankLabels(l);
      }
    });
  }

  // Where id stands in text as a name of its own, not in a longer one. A name
  // can hold single dashes (api-gw), and an arrow can end in x or o (A-xB).
  at(text: string, id: string): number[] {
    const out: number[] = [];
    if (!id) return out;
    for (let i = text.indexOf(id); i >= 0; i = text.indexOf(id, i + 1)) {
      const before = text.slice(0, i);
      const after = text.slice(i + id.length);
      const head = /[-=.][xo]$/.test(before);
      if (!head && (isWord(before.slice(-1) || undefined) || (before.endsWith("-") && isWord(before[before.length - 2])))) continue;
      const tail = after.startsWith("-x") && this.ids.some((o) => after.slice(2).replace(/^[+-]/, "").startsWith(o));
      if (!tail && (isWord(after[0]) || (after[0] === "-" && isWord(after[1])))) continue;
      const longer = this.ids.some((o) => {
        if (o.length <= id.length || !o.includes(id)) return false;
        for (let k = o.indexOf(id); k >= 0; k = o.indexOf(id, k + 1)) if (text.startsWith(o, i - k)) return true;
        return false;
      });
      if (!longer) out.push(i);
    }
    return out;
  }

  // The line a box is on: where it is declared or gets its label, else the
  // first that names it.
  box(id: string): number {
    const declares = (l: string, i: number): boolean => {
      const word = (re: RegExp) => {
        const m = re.exec(l);
        return m !== null && this.at(l, id).includes(m[0].length);
      };
      switch (this.kind) {
        case "sequence":
          return word(/^\s*(?:create\s+)?(?:participant|actor)\s+/);
        case "class":
          return word(/^\s*class\s+`?/);
        case "entity":
          return word(/^\s*"?/) && /^"?\s*(\[[^\]]*\])?\s*\{/.test(l.slice(/^\s*"?/.exec(l)![0].length + id.length));
        case "state":
          return word(/^\s*state\s+(?:"[^"]*"\s+as\s+)?/);
        default:
          return this.at(this.names[i], id).some((p) => /^(\s*[[({]|>|@\{)/.test(this.names[i].slice(p + id.length)));
      }
    };
    const line = this.lines.findIndex((l, i) => !/^\s*%%/.test(l) && declares(l, i));
    return line >= 0 ? line : this.names.findIndex((l) => this.at(l, id).length > 0);
  }

  group(id: string, title: string): number {
    if (this.kind === "state") return this.box(id);
    const starts = this.lines.findIndex((l) => {
      const m = /^\s*(?:subgraph|namespace)\s+/.exec(l);
      return m !== null && this.at(l, id).includes(m[0].length);
    });
    return starts >= 0 ? starts : this.lines.findIndex((l) => /^\s*subgraph\b/.test(l) && l.includes(title));
  }

  // The lines that draw an arrow from one name to another.
  arrows(from: string, to: string): number[] {
    const out: number[] = [];
    this.names.forEach((l, i) => {
      if (/^\s*(?:create\s+)?(?:participant|actor)\b/.test(l) && this.kind === "sequence") return;
      const joined = this.at(l, from).some((p) =>
        this.at(l, to).some((q) => {
          if (q < p + from.length) return false;
          const between = l.slice(p + from.length, q);
          if (!/[-=~.]/.test(between)) return false;
          return between.includes("&") || !this.ids.some((id) => this.at(between, id).length > 0);
        })
      );
      if (joined) out.push(i);
    });
    return out;
  }
}

// parts reads the SVG that mermaid drew of definition.
export function diagramParts(svg: Element, definition: string): DiagramPart[] {
  const lines = definition.split("\n");
  const prefix = svg.id + "-";
  const own = (el: Element) => (el.id.startsWith(prefix) ? el.id.slice(prefix.length) : el.id);
  const names = new Map<string, string>(); // a box's name in the source → its label
  const keys = new Map<string, string>(); // its name inside an arrow's id → its name
  const boxes: { el: Element; id: string; group: boolean }[] = [];
  const box = (el: Element, id: string, label: string, key = id, group = false): void => {
    // A dot of a state diagram has no name in the source.
    if (!clean(label) && /(^|_)(start|end)$/.test(id)) return;
    if (!names.has(id)) names.set(id, clean(label) || id);
    keys.set(key, id);
    boxes.push({ el, id, group });
  };
  for (const el of svg.querySelectorAll("g.node[id], g.architecture-service[id]")) {
    const raw = own(el);
    const m = /^(flowchart|state|classId|entity)-(.+)-\d+$/.exec(raw);
    if (m?.[1] === "entity") box(el, m[2], m[2], raw);
    else if (m?.[1] === "classId") box(el, m[2], m[2]);
    else box(el, m ? m[2] : raw.replace(/^service-/, ""), el.textContent ?? "");
  }
  for (const el of svg.querySelectorAll("g.cluster[id], g.statediagram-cluster[id]")) {
    const raw = own(el);
    box(el, /^state-(.+)-\d+$/.exec(raw)?.[1] ?? raw, el.querySelector(".cluster-label")?.textContent || el.textContent || "", undefined, true);
  }
  for (const el of svg.querySelectorAll('g[data-et="participant"][data-id]')) {
    box(el, el.getAttribute("data-id")!, el.textContent ?? "");
  }

  const source = new Source(lines, [...names.keys()]);
  const out: DiagramPart[] = boxes.map(({ el, id, group }) => {
    const text = names.get(id)!;
    const els = [el, ...svg.querySelectorAll(`[data-et="life-line"][data-id="${CSS.escape(id)}"]`)];
    return { text, line: group ? source.group(id, text) : source.box(id), els };
  });

  // Arrows. The n-th arrow between two boxes is on the n-th line that joins
  // them. When the numbers differ, some line was not understood, and a line
  // without the arrow's label is not its line: then it gets none.
  const pairs = new Map<string, { part: DiagramPart; label: string }[]>();
  const arrow = (els: Element[], from: string, to: string, label: string, line = -1): void => {
    const name = (id: string) => names.get(id) ?? id;
    const part = { text: clean(`${name(from)} → ${name(to)}${label ? ": " + label : ""}`), line, els };
    const pair = from + "\n" + to;
    pairs.set(pair, [...(pairs.get(pair) ?? []), { part, label }]);
    out.push(part);
  };
  const says = (line: number, label: string): boolean => {
    const words = label.match(/[\p{L}\p{N}]+/gu) ?? [];
    return words.length === 0 || words.some((w) => lines[line].includes(w));
  };
  const labelOf = (id: string) => svg.querySelector(`g.label[data-id="${CSS.escape(id)}"]`);
  // A state diagram only numbers its arrows, in the order of the source.
  const transitions = lines
    .map((l, line) => ({ m: /^\s*(\[\*\]|[^\s:[\]]+)\s*-->\s*(\[\*\]|[^\s:[\]]+)/.exec(l), line }))
    .filter((t) => t.m);
  const edges = [...svg.querySelectorAll('[data-et="edge"][data-id]')];
  const numbered = edges.filter((e) => /^edge\d+$/.test(e.getAttribute("data-id")!)).length;
  for (const el of edges) {
    const id = el.getAttribute("data-id")!;
    const shown = labelOf(id);
    const els = shown ? [el, shown] : [el];
    const label = clean(shown?.textContent);
    const n = /^edge(\d+)$/.exec(id);
    if (n) {
      const t = transitions[Number(n[1])];
      if (numbered === transitions.length && t && says(t.line, label)) arrow(els, t.m![1], t.m![2], label, t.line);
      continue;
    }
    const middle = id.replace(/^(L|id)_/, "").replace(/_\d+$/, "");
    const ends = [...keys.keys()].filter((k) => middle.startsWith(k + "_") && keys.has(middle.slice(k.length + 1)));
    if (ends.length !== 1) continue; // names with "_" can read in two ways
    arrow(els, keys.get(ends[0])!, keys.get(middle.slice(ends[0].length + 1))!, label);
  }
  const messages = [...svg.querySelectorAll('[data-et="message"][data-from][data-to]')];
  const texts = [...svg.querySelectorAll(".messageText")];
  messages.forEach((el, i) => {
    const shown = texts.length === messages.length ? texts[i] : null;
    arrow(shown ? [el, shown] : [el], el.getAttribute("data-from")!, el.getAttribute("data-to")!, clean(shown?.textContent));
  });
  for (const [pair, arrows] of pairs) {
    if (arrows.every((a) => a.part.line >= 0)) continue;
    const [from, to] = pair.split("\n");
    const on = source.arrows(from, to);
    if (on.length === arrows.length && arrows.every((a, i) => says(on[i], a.label))) arrows.forEach((a, i) => (a.part.line = on[i]));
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
        const part = parts.find((p) => p.els.some((el) => el.contains(target)));
        const block = blockOf(box);
        if (!part || !block) return;
        e.stopPropagation();
        // The menus on the page close on a click that reaches the document.
        document.body.dispatchEvent(new MouseEvent("click", { bubbles: true }));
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
