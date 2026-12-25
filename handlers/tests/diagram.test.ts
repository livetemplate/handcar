import { diagramHandler, diagramParts, noteDrawn } from "../src/diagram";

if (!(globalThis as any).CSS?.escape) (globalThis as any).CSS = { escape: (s: string) => s.replace(/"/g, '\\"') };

// The markup mermaid 11.15 gives the parts, less what nothing reads. The e2e
// (TestE2E_DiagramParts) runs the real one.
function draw(inner: string): Element {
  const d = document.createElement("div");
  d.innerHTML = `<svg id="mmd-svg-0">${inner}</svg>`;
  return d.firstElementChild!;
}
const node = (id: string, label = id, n = 0) => `<g class="node" id="mmd-svg-0-flowchart-${id}-${n}"><rect></rect><text>${label}</text></g>`;
const edge = (id: string, label = "") => `<path data-et="edge" data-id="${id}"></path><g class="label" data-id="${id}">${label}</g>`;
const says = (svg: Element, def: string[]) => diagramParts(svg, def.join("\n")).map((p) => `${p.text} @${p.line}`);

describe("diagramParts", () => {
  test("a box is on the line that labels it, not the first that names it", () => {
    expect(says(draw(node("A") + node("DB", "Store")), ["graph TD", "A --> DB", 'DB[("Store")]'])).toEqual(["A @1", "Store @2"]);
  });

  test("a name inside a label, a comment or a longer name is not the box", () => {
    expect(says(draw(node("Web") + node("api")), ["graph TD", "%% Web api", "X[Web page] --> api-gw", "Web --> api"])).toEqual(["Web @3", "api @3"]);
  });

  test("names with underscores are read against the boxes that exist", () => {
    const svg = draw(node("a_b") + node("c") + edge("L_a_b_c_0"));
    expect(says(svg, ["graph TD", "a_b --> c"])).toContain("a_b → c @1");
  });

  test("an arrow whose ends read in two ways is no part", () => {
    const svg = draw(node("a") + node("a_b") + node("b_c") + node("c") + edge("L_a_b_c_0"));
    expect(diagramParts(svg, "graph TD\na --> b_c").some((p) => p.text.includes("→"))).toBe(false);
  });

  test("two arrows between the same boxes keep their order", () => {
    const svg = draw(node("A") + node("B") + edge("L_A_B_0", "one") + edge("L_A_B_2", "two"));
    expect(says(svg, ["graph TD", "A -->|one| B", "B --> C", "A -->|two| B"]).slice(2)).toEqual(["A → B: one @1", "A → B: two @3"]);
  });

  test("a line that cannot be told apart is left out, the name is not", () => {
    const svg = draw(node("A") + node("B") + edge("L_A_B_0"));
    // Two lines seem to join them, and there is one arrow.
    expect(says(svg, ["graph TD", "A --> B", "A --> B"])[2]).toBe("A → B @-1");
  });

  test("a chain joins only neighbors", () => {
    const svg = draw(node("A") + node("B") + node("C") + edge("L_A_B_0") + edge("L_B_C_0") + edge("L_A_C_0"));
    expect(says(svg, ["graph TD", "A --> B --> C", "A --> C"]).slice(3)).toEqual(["A → B @1", "B → C @1", "A → C @2"]);
  });

  test("numbered state arrows need as many lines", () => {
    const svg = draw(edge("edge0", "go"));
    expect(says(svg, ["stateDiagram-v2", "A --> B : go"])).toEqual(["A → B: go @1"]);
    expect(says(svg, ["stateDiagram-v2", "A --> B : go", "B --> C"])).toEqual([]);
  });

  test("an unknown kind of diagram has no parts", () => {
    expect(says(draw('<g class="slice"><path></path></g>'), ["pie", '"a": 1'])).toEqual([]);
  });

  test("a very long label is cut", () => {
    expect(diagramParts(draw(node("A", "x".repeat(500))), "graph TD\nA")[0].text).toHaveLength(200);
  });
});

describe("lvt-x:diagram", () => {
  function page(marks = "[]", picked = ""): { host: HTMLElement; sent: unknown[]; ctx: any; run: () => void } {
    document.body.innerHTML =
      `<div class="md-view"><div class="md-block" data-diagram-marks='${marks}' data-diagram-picked="${picked}">` +
      `<div class="md-rendered" data-from="4" data-to="6"><div class="md-mermaid"><svg id="mmd-svg-0">` +
      node("A") + node("B") + edge("L_A_B_0") + '<g class="bg"></g></svg></div></div></div></div>';
    const host = document.querySelector<HTMLElement>(".md-view")!;
    const sent: unknown[] = [];
    const ctx = { value: "selectDiagramPart", send: (m: unknown) => sent.push(m), signal: new AbortController().signal, wrapperRoot: host };
    diagramHandler.onElementAdded!(host, ctx as any);
    diagramHandler.onElement!(host, ctx as any);
    return { host, sent, ctx, run: () => diagramHandler.onElement!(host, ctx as any) };
  }
  const box = () => document.querySelector(".md-mermaid")!;
  const click = (el: Element) => el.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));

  test("a tap on a part is its own, one beside it is the block's", () => {
    const { host, sent } = page();
    const block = jest.fn();
    host.querySelector(".md-rendered")!.addEventListener("click", block);
    click(document.querySelector("rect")!); // not drawn yet: the block's
    expect(block).toHaveBeenCalledTimes(1);
    noteDrawn(box(), "graph TD\nA\nA --> B");
    click(document.querySelector("rect")!);
    click(document.querySelector(".dg-hit")!);
    expect(sent).toEqual([
      { action: "selectDiagramPart", data: { from: 5, to: 5, text: "A" } },
      { action: "selectDiagramPart", data: { from: 6, to: 6, text: "A → B" } },
    ]);
    expect(block).toHaveBeenCalledTimes(1);
    click(document.querySelector(".bg")!);
    expect(block).toHaveBeenCalledTimes(2);
  });

  test("marks follow the server, whichever comes first", () => {
    const { host, run } = page('["A → B"]', "A");
    noteDrawn(box(), "graph TD\nA --> B");
    const a = document.querySelector("g.node")!;
    const arrow = document.querySelector("path[data-et]")!;
    expect(a.classList.contains("dg-picked")).toBe(true);
    expect(a.classList.contains("dg-commented")).toBe(false);
    expect(arrow.classList.contains("dg-commented")).toBe(true);
    host.querySelector(".md-block")!.setAttribute("data-diagram-marks", "[]");
    host.querySelector(".md-block")!.setAttribute("data-diagram-picked", "");
    run();
    expect(document.querySelector(".dg-commented, .dg-picked")).toBeNull();
  });
});
