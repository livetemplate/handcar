// A button in a list keeps the focus when the server answers with the list in
// another order. The client gives the focus back to the last text field instead,
// which scrolls the page away from the row, or to nothing, which leaves a person
// with a keyboard at the top of the page.
//
//   <form lvt-x:keep-focus="button"> … <button name="move" data-item="o3" data-dir="up">
//
// The button is found again by its name and its data. If it is disabled now or
// gone, the first other button of its row (the nearest [data-key]) gets the focus.
import type { DeclarativeHandler } from "@livetemplate/client";

interface Pressed {
  name: string;
  data: string;
  row: string | null;
}

const pressed = new WeakMap<Element, Pressed>();

const nameOf = (b: HTMLButtonElement): string => b.name || b.getAttribute("lvt-on:click") || "";
const dataOf = (b: HTMLElement): string => JSON.stringify(Object.entries(b.dataset).filter(([k]) => !k.startsWith("lvt")).sort());

function giveBack(host: Element, p: Pressed): void {
  const buttons = [...host.querySelectorAll<HTMLButtonElement>("button")];
  let to = buttons.find((b) => !b.disabled && nameOf(b) === p.name && dataOf(b) === p.data);
  if (!to && p.row) {
    to = buttons.find((b) => !b.disabled && b.closest("[data-key]")?.getAttribute("data-key") === p.row);
  }
  if (!to) return;
  if (document.activeElement !== to) to.focus({ preventScroll: true });
  to.scrollIntoView?.({ block: "nearest" });
}

export const keepFocusHandler: DeclarativeHandler = {
  attribute: "lvt-x:keep-focus",
  onElementAdded: (host, ctx) => {
    const opts = { capture: true, signal: ctx.signal };
    host.addEventListener(
      "click",
      (e) => {
        const b = (e.target as Element | null)?.closest?.("button");
        if (b) pressed.set(host, { name: nameOf(b), data: dataOf(b), row: b.closest("[data-key]")?.getAttribute("data-key") ?? null });
      },
      opts
    );
    // The reviewer went on to something else.
    for (const type of ["pointerdown", "keydown"]) host.addEventListener(type, () => pressed.delete(host), opts);
  },
  onElement: (host) => {
    const p = pressed.get(host);
    if (!p) return;
    // After the client has given the focus back in its own way.
    requestAnimationFrame(() => {
      if (pressed.get(host) === p) giveBack(host, p);
    });
  },
};
