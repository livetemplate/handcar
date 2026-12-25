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

  const lineOf = (svg: Element, def: string[], text: string) => diagramParts(svg, def.join("\n")).find((p) => p.text === text)?.line;
  const participant = (id: string, label = id) => `<g data-et="participant" data-id="${id}"><text>${label}</text></g>`;
  const messages = (...m: [string, string, string][]) =>
    m.map(([f, t]) => `<line data-et="message" data-from="${f}" data-to="${t}"></line>`).join("") + m.map(([, , l]) => `<text class="messageText">${l}</text>`).join("");

  test("the lines of a composite state follow the numbers, not the drawing", () => {
    const svg = draw(edge("edge0") + edge("edge3", "error") + edge("edge4", "retry") + edge("edge1") + edge("edge2", "close"));
    const def = ["stateDiagram-v2", "[*] --> Active", "state Active {", "[*] --> Open", "Open --> Closed : close", "}", "Active --> Failed : error", "Failed --> Active : retry"];
    expect(says(svg, def).sort()).toEqual(["Active → Failed: error @6", "Failed → Active: retry @7", "Open → Closed: close @4", "[*] → Active @1", "[*] → Open @3"]);
  });

  test("arrows that end in x or o are read too", () => {
    const seq = draw(participant("Client") + participant("Server") + messages(["Client", "Server", "request"], ["Client", "Server", "timeout"], ["Client", "Server", "lost"]));
    const def = ["sequenceDiagram", "Client->>Server: request", "Client-xServer: timeout", "Client--xServer: lost"];
    expect(says(seq, def).slice(2)).toEqual(["Client → Server: request @1", "Client → Server: timeout @2", "Client → Server: lost @3"]);
    const flow = draw(node("A") + node("C") + edge("L_A_C_0") + edge("L_A_C_1") + edge("L_A_C_2"));
    expect(says(flow, ["graph LR", "A--xC", "A-->C", "A--oC"]).slice(2)).toEqual(["A → C @1", "A → C @2", "A → C @3"]);
  });

  test("a line that is not understood gives no line, never a wrong one", () => {
    const svg = draw(node("A") + node("C") + edge("L_A_C_0") + edge("L_A_C_1"));
    expect(says(svg, ["graph LR", "A ?? C", "A --> C"]).slice(2)).toEqual(["A → C @-1", "A → C @-1"]);
    const labelled = draw(node("A") + node("C") + edge("L_A_C_0", "owns"));
    expect(says(labelled, ["graph LR", "A --> C"])[2]).toBe("A → C: owns @-1");
  });

  test("entity relations with bars on both sides", () => {
    const entity = (id: string, n: number) => `<g class="node" id="mmd-svg-0-entity-${id}-${n}"><text>${id}</text></g>`;
    const svg = draw(entity("CUSTOMER", 0) + entity("ADDRESS", 1) + edge("id_entity-CUSTOMER-0_entity-ADDRESS-1_0", "uses") + edge("id_entity-CUSTOMER-0_entity-ADDRESS-1_1", "owns"));
    const def = ["erDiagram", "CUSTOMER }|..|{ ADDRESS : uses", "CUSTOMER ||--o{ ADDRESS : owns", "ADDRESS {", "string CUSTOMER", "}"];
    expect(says(svg, def)).toEqual(["CUSTOMER @1", "ADDRESS @3", "CUSTOMER → ADDRESS: uses @1", "CUSTOMER → ADDRESS: owns @2"]);
  });

  test("a style, a group's title or another's alias does not draw a box", () => {
    const flow = draw(node("Web") + node("API") + node("DB", "Main"));
    const def = ["graph TD", "class API,DB hot", "subgraph Web tier", "Web --> API", "end", "subgraph data [DB and Cache]", "DB[(Main)]", "end"];
    expect(says(flow, def)).toEqual(["Web @3", "API @3", "Main @6"]);
    const seq = draw(participant("W", "Web to API") + participant("API", "Gateway"));
    expect(says(seq, ["sequenceDiagram", "participant W as Web to API", "participant API as Gateway"])).toEqual(["Web to API @1", "Gateway @2"]);
  });

  test("a name in a member, a message or a label does not draw a box", () => {
    const cls = (id: string, n: number) => `<g class="node" id="mmd-svg-0-classId-${id}-${n}"><text>${id}</text></g>`;
    expect(says(draw(cls("Order", 0) + cls("Item", 1)), ["classDiagram", "class Order {", "+Item[] items", "}", "class Item {", "}"])).toEqual(["Order @1", "Item @4"]);
    expect(says(draw(cls("Order", 0) + cls("Item", 1)), ["classDiagram", "class Order {", "+Item item", "}", "Order --> Item"])).toEqual(["Order @1", "Item @4"]);
    expect(lineOf(draw(participant("Web") + participant("API") + participant("DB")), ["sequenceDiagram", "Web->>API: ask DB (main)", "API->>DB: read"], "DB")).toBe(2);
    expect(lineOf(draw(node("A") + node("B", "Bee")), ["graph TD", 'A -->|"calls B (v1)"| D', "A -- via B (x) --> D", "C --> B[Bee]"], "Bee")).toBe(3);
  });

  test("names in any script", () => {
    const svg = draw(node("客户管理") + node("客户") + node("订单") + edge("L_客户_订单_0"));
    expect(says(svg, ["graph TD", "客户管理 --> 订单", "客户 --> 订单"])).toEqual(["客户管理 @1", "客户 @2", "订单 @1", "客户 → 订单 @2"]);
    expect(lineOf(draw(node("Client") + node("café") + node("caf")), ["graph TD", "Client --> café", "caf --> café"], "caf")).toBe(2);
  });

  test("the dots of a state diagram are no parts, whatever holds them", () => {
    const dot = (id: string) => `<g class="node" id="mmd-svg-0-state-${id}-0"><circle></circle></g>`;
    expect(says(draw(dot("root_start") + dot("Running_end")), ["stateDiagram-v2", "[*] --> A"])).toEqual([]);
  });

  test("an arrow from a group is the group's", () => {
    const group = '<g class="cluster" id="mmd-svg-0-a_b"><g class="cluster-label">Group</g></g>';
    const svg = draw(group + node("a") + node("c") + edge("L_a_b_c_0"));
    expect(says(svg, ["graph TD", "subgraph a_b [Group]", "a", "end", "a_b --> c"])).toContain("Group → c @4");
    const twice = draw(group + node("a") + node("b_c") + node("c") + edge("L_a_b_c_0"));
    expect(says(twice, ["graph TD", "a_b --> c"]).some((s) => s.includes("→"))).toBe(false);
  });

  test("a large diagram is read quickly", () => {
    const n = 400;
    const ids = [...Array(n).keys()].map((i) => "node_" + i);
    const svg = draw(ids.map((id) => node(id)).join("") + ids.slice(1).map((id, i) => edge(`L_${ids[i]}_${id}_0`)).join(""));
    const start = Date.now();
    const parts = diagramParts(svg, ["graph TD", ...ids.slice(1).map((id, i) => `${ids[i]} -->|${"-- ".repeat(40)}| ${id}`)].join("\n"));
    expect(parts).toHaveLength(2 * n - 1);
    expect(Date.now() - start).toBeLessThan(5000);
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
