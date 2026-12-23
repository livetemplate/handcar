// lvt-fx:copy="<text>" copies its value when the element is clicked, and sets
// data-copied on it for a moment, for the page to style. Give the element
// lvt-ignore-attrs too, or a render in that moment takes data-copied away.

const bound = new WeakSet<Element>();
const COPIED_MS = 2000;

export function handleCopyDirectives(root: Element): void {
  root.querySelectorAll<HTMLElement>("[lvt-fx\\:copy]").forEach((el) => {
    if (bound.has(el)) return;
    bound.add(el);
    el.addEventListener("click", () => {
      // Read at the click: a render can change the value and keep the element.
      void copyText(el.getAttribute("lvt-fx:copy") ?? "", el).then((ok) => {
        if (!ok) return;
        el.setAttribute("data-copied", "");
        setTimeout(() => el.removeAttribute("data-copied"), COPIED_MS);
      });
    });
  });
}

// copyText puts text on the clipboard and reports whether it got there. The
// clipboard API exists only on https and localhost. A review opened over plain
// http, as from a phone, needs the older command, which copies a selection.
async function copyText(text: string, near: HTMLElement): Promise<boolean> {
  if (text === "") return false;
  if (navigator.clipboard && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // refused (permissions, no focus): the older command may still work
    }
  }
  const box = document.createElement("textarea");
  box.value = text;
  box.readOnly = true; // no keyboard on a phone
  box.setAttribute("aria-hidden", "true");
  // Off to the eye only: a box that is not displayed cannot be selected. 16px,
  // or iOS zooms the page to it.
  box.style.cssText = "position:fixed;top:0;left:0;opacity:0;font-size:16px;pointer-events:none";
  document.body.appendChild(box);
  try {
    box.focus({ preventScroll: true });
    box.setSelectionRange(0, text.length);
    return document.execCommand("copy");
  } catch {
    return false;
  } finally {
    box.remove();
    near.focus({ preventScroll: true });
  }
}
