import { vi } from "vitest";

type ResizeCallback = (entries: ResizeObserverEntry[], observer: ResizeObserver) => void;
type IntersectionCallback = (
  entries: IntersectionObserverEntry[],
  observer: IntersectionObserver,
) => void;

interface ObservedResize {
  callback: ResizeCallback;
  observer: ResizeObserver;
  targets: Set<Element>;
}

interface ObservedIntersection {
  callback: IntersectionCallback;
  observer: IntersectionObserver;
  targets: Set<Element>;
}

/**
 * Deterministic `ResizeObserver` / `IntersectionObserver` stand-ins (jsdom has no layout).
 * Observers never fire on their own; tests drive them explicitly. Undo with `vi.unstubAllGlobals()`.
 */
export function installObserverMocks() {
  const resizeObservers: ObservedResize[] = [];
  const intersectionObservers: ObservedIntersection[] = [];

  class MockResizeObserver {
    private readonly record: ObservedResize;
    constructor(callback: ResizeCallback) {
      this.record = {
        callback,
        observer: this as unknown as ResizeObserver,
        targets: new Set(),
      };
      resizeObservers.push(this.record);
    }
    observe(target: Element) {
      this.record.targets.add(target);
    }
    unobserve(target: Element) {
      this.record.targets.delete(target);
    }
    disconnect() {
      this.record.targets.clear();
    }
  }

  class MockIntersectionObserver {
    readonly root = null;
    readonly rootMargin = "0px";
    readonly thresholds = [0];
    private readonly record: ObservedIntersection;
    constructor(callback: IntersectionCallback) {
      this.record = {
        callback,
        observer: this as unknown as IntersectionObserver,
        targets: new Set(),
      };
      intersectionObservers.push(this.record);
    }
    observe(target: Element) {
      this.record.targets.add(target);
    }
    unobserve(target: Element) {
      this.record.targets.delete(target);
    }
    disconnect() {
      this.record.targets.clear();
    }
    takeRecords() {
      return [];
    }
  }

  vi.stubGlobal("ResizeObserver", MockResizeObserver);
  vi.stubGlobal("IntersectionObserver", MockIntersectionObserver);

  return {
    /** Reports `width` × `height` for every observed element matching `target`. */
    resize(target: Element, width: number, height = 600) {
      for (const record of resizeObservers) {
        if (record.targets.has(target)) {
          record.callback(
            [
              {
                target,
                contentRect: { width, height } as DOMRectReadOnly,
              } as ResizeObserverEntry,
            ],
            record.observer,
          );
        }
      }
    },
    intersect(target: Element, isIntersecting: boolean) {
      for (const record of intersectionObservers) {
        if (record.targets.has(target)) {
          record.callback(
            [{ target, isIntersecting } as IntersectionObserverEntry],
            record.observer,
          );
        }
      }
    },
    observedIntersectionTargets(): Element[] {
      return intersectionObservers.flatMap((r) => [...r.targets]);
    },
  };
}
