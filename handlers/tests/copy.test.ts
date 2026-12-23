import { handleCopyDirectives } from "../src/copy";

const flush = () => new Promise((r) => setTimeout(r, 0));

function page(value: string): HTMLButtonElement {
  document.body.innerHTML = "<button>copy</button>";
  const b = document.querySelector("button")!;
  b.setAttribute("lvt-fx:copy", value);
  handleCopyDirectives(document.body);
  handleCopyDirectives(document.body); // a second render binds nothing twice
  return b;
}

function secure(on: boolean, writeText?: jest.Mock): void {
  Object.defineProperty(window, "isSecureContext", { value: on, configurable: true });
  Object.defineProperty(navigator, "clipboard", { value: writeText && { writeText }, configurable: true });
}

describe("lvt-fx:copy", () => {
  it("copies the value it has at the click, once", async () => {
    const writeText = jest.fn().mockResolvedValue(undefined);
    secure(true, writeText);
    const b = page("old");
    b.setAttribute("lvt-fx:copy", "new");
    b.click();
    await flush();
    expect(writeText.mock.calls).toEqual([["new"]]);
    expect(b.hasAttribute("data-copied")).toBe(true);
  });

  it("copies a selection over plain http, and leaves nothing behind", async () => {
    secure(false);
    let copied = "";
    document.execCommand = jest.fn(() => {
      copied = (document.activeElement as HTMLTextAreaElement).value;
      return true;
    });
    const b = page("http://10.0.0.2/?token=x");
    b.click();
    await flush();
    expect(copied).toBe("http://10.0.0.2/?token=x");
    expect(b.hasAttribute("data-copied")).toBe(true);
    expect(document.querySelector("textarea")).toBeNull();
    expect(document.activeElement).toBe(b);
  });

  it("does not say copied when the browser refuses", async () => {
    secure(true, jest.fn().mockRejectedValue(new Error("no")));
    document.execCommand = jest.fn(() => false);
    const b = page("x");
    b.click();
    await flush();
    expect(b.hasAttribute("data-copied")).toBe(false);
  });
});
