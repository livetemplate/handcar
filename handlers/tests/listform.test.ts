import { freshFieldsHandler, keepFocusHandler } from "../src/listform";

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

describe("lvt-x:fresh-fields", () => {
  test("a form sends only the field that was just typed in", () => {
    document.body.innerHTML = '<form><textarea name="a">old a</textarea><textarea name="b">old b</textarea><input name="c" value="1"></form>';
    const form = document.querySelector("form")!;
    freshFieldsHandler.onElementAdded!(form, { value: "2000", signal: new AbortController().signal, wrapperRoot: form } as any);
    const sent = () => {
      const data = new FormData(form);
      // jsdom fires no formdata event for a FormData that a script makes.
      if (data.has("a") && data.has("b")) form.dispatchEvent(Object.assign(new Event("formdata"), { formData: data }));
      return Object.fromEntries(data.entries());
    };
    expect(sent()).toEqual({ c: "1" });
    const b = form.querySelector<HTMLTextAreaElement>('[name="b"]')!;
    b.value = "typed";
    b.dispatchEvent(new Event("input", { bubbles: true }));
    expect(sent()).toEqual({ b: "typed", c: "1" });
    const now = Date.now();
    const clock = jest.spyOn(Date, "now").mockReturnValue(now + 3000);
    expect(sent()).toEqual({ c: "1" });
    clock.mockRestore();
  });
});
