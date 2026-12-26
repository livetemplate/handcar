import { keepFocusHandler } from "../src/keepfocus";

const frame = () => new Promise((r) => requestAnimationFrame(() => r(null)));

describe("lvt-x:keep-focus", () => {
  function list(rows: { id: string; up: boolean }[]): string {
    return rows
      .map(
        (r) =>
          `<div data-key="${r.id}"><textarea></textarea><button name="move" data-item="${r.id}" data-dir="up"${r.up ? "" : " disabled"}>up</button>` +
          `<button name="move" data-item="${r.id}" data-dir="down">down</button></div>`
      )
      .join("");
  }
  function page(): { host: HTMLElement; show: (rows: { id: string; up: boolean }[]) => Promise<unknown>; button: (id: string, dir: string) => HTMLButtonElement } {
    document.body.innerHTML = "<form></form>";
    const host = document.querySelector("form")!;
    host.addEventListener("submit", (e) => e.preventDefault());
    const ctx = { value: "", signal: new AbortController().signal, wrapperRoot: host } as any;
    keepFocusHandler.onElementAdded!(host, ctx);
    const show = (rows: { id: string; up: boolean }[]) => {
      host.innerHTML = list(rows);
      host.querySelector("textarea")!.focus(); // as the client does
      keepFocusHandler.onElement!(host, ctx);
      return frame();
    };
    return { host, show, button: (id, dir) => host.querySelector<HTMLButtonElement>(`button[data-item="${id}"][data-dir="${dir}"]`)! };
  }

  test("the pressed button has the focus in the new list", async () => {
    const { show, button } = page();
    await show([{ id: "a", up: false }, { id: "b", up: true }, { id: "c", up: true }]);
    expect(document.activeElement!.tagName).toBe("TEXTAREA"); // nothing was pressed
    button("c", "up").click();
    await show([{ id: "a", up: false }, { id: "c", up: true }, { id: "b", up: true }]);
    expect(document.activeElement).toBe(button("c", "up"));
  });

  test("when it is disabled now, another button of its row has it", async () => {
    const { show, button } = page();
    await show([{ id: "a", up: false }, { id: "b", up: true }]);
    button("b", "up").click();
    await show([{ id: "b", up: false }, { id: "a", up: true }]);
    expect(document.activeElement).toBe(button("b", "down"));
  });

  test("a press of another thing ends it", async () => {
    const { host, show, button } = page();
    await show([{ id: "a", up: false }, { id: "b", up: true }]);
    button("b", "up").click();
    host.querySelector("textarea")!.dispatchEvent(new MouseEvent("pointerdown", { bubbles: true }));
    await show([{ id: "b", up: false }, { id: "a", up: true }]);
    expect(document.activeElement!.tagName).toBe("TEXTAREA");
  });
});
