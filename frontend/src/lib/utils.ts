import { type ClassValue, clsx } from "clsx";
import { extendTailwindMerge } from "tailwind-merge";

const twMerge = extendTailwindMerge({
  extend: {
    theme: {
      text: [
        "micro",
        "caption",
        "meta",
        "ui",
        "control",
        "body",
        "reading",
        "section",
        "title-sm",
        "title",
        "page",
        "kpi",
        "display",
      ],
      shadow: ["well", "raised", "overlay", "modal", "focus"],
    },
  },
});

export function cn(...inputs: ClassValue[]): string {
  return twMerge(clsx(inputs));
}

/** Clipboard write that resolves `false` instead of throwing when unavailable or denied. */
export async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Denied by the host: callers keep their idle label.
  }
  return false;
}
