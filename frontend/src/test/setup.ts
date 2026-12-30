import "@testing-library/jest-dom/vitest";
import { cleanup } from "@testing-library/react";
import { afterEach } from "vitest";

if (typeof globalThis.ResizeObserver === "undefined") {
  globalThis.ResizeObserver = class ResizeObserver {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
}

if (typeof Element !== "undefined" && typeof Element.prototype.scrollIntoView !== "function") {
  Object.defineProperty(Element.prototype, "scrollIntoView", {
    configurable: true,
    writable: true,
    value: () => {},
  });
}

if (typeof window !== "undefined" && typeof window.matchMedia !== "function") {
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    writable: true,
    value: (query: string): MediaQueryList => ({
      matches: false,
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    }),
  });
}

// jsdom has no layout engine (clientWidth/clientHeight are always 0) and no 2D canvas text measurement.
// Provide minimal deterministic geometry for virtualized viewports and zrender text metrics in tests.
Object.defineProperty(HTMLElement.prototype, "clientWidth", {
  configurable: true,
  get(this: HTMLElement) {
    const testId = this.getAttribute("data-testid");
    if (
      testId === "virtual-scroll-viewport" ||
      testId === "admin-logs-viewport"
    ) {
      return 960;
    }
    return 0;
  },
});

Object.defineProperty(HTMLElement.prototype, "clientHeight", {
  configurable: true,
  get(this: HTMLElement) {
    const testId = this.getAttribute("data-testid");
    if (
      testId === "virtual-scroll-viewport" ||
      testId === "admin-logs-viewport"
    ) {
      return 420;
    }
    return 0;
  },
});

HTMLCanvasElement.prototype.getContext = (() => ({
  font: "",
  measureText: (text: string) => ({ width: text.length * 7 }),
  fillRect: () => {},
  clearRect: () => {},
  save: () => {},
  restore: () => {},
  scale: () => {},
  translate: () => {},
  beginPath: () => {},
  closePath: () => {},
  stroke: () => {},
  fill: () => {},
})) as unknown as typeof HTMLCanvasElement.prototype.getContext;

afterEach(() => {
  cleanup();
});
