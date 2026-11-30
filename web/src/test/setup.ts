import '@testing-library/jest-dom/vitest';
import { cleanup } from '@testing-library/react';
import { toast } from 'sonner';
import { afterEach, beforeEach, vi } from 'vitest';

class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}

// jsdom has no Element.scrollTo; the Ask screen's answer list calls it to stay
// pinned to the bottom, so a no-op keeps the call from throwing in tests.
if (!HTMLElement.prototype.scrollTo) {
  HTMLElement.prototype.scrollTo = function scrollTo() {};
}

// jsdom has no pointer capture; sonner's toast swipe handler calls it on a
// pointerdown that bubbles from the Retry action.
if (!Element.prototype.setPointerCapture) {
  Element.prototype.setPointerCapture = function setPointerCapture() {};
}

// Timers a test started that have neither run nor been cleared. Radix
// HoverCard starts an open timer on every pointerenter and every focus but
// keeps only the latest id, so a click (which fires both) leaves a timer that
// unmounting cannot clear. Left alone it fires after the test, and after a
// file's last test jsdom is already gone, so React throws "window is not
// defined" as an unhandled error that fails the run.
const pendingTimers = new Set<ReturnType<typeof setTimeout>>();
const realSetTimeout = globalThis.setTimeout;
const realClearTimeout = globalThis.clearTimeout;

globalThis.setTimeout = ((handler: TimerHandler, delay?: number, ...args: unknown[]) => {
  const id = realSetTimeout(
    (...callbackArgs: unknown[]) => {
      pendingTimers.delete(id);
      if (typeof handler === 'function') handler(...callbackArgs);
    },
    delay,
    ...args,
  );
  pendingTimers.add(id);
  return id;
}) as unknown as typeof setTimeout;

globalThis.clearTimeout = ((id?: ReturnType<typeof setTimeout>) => {
  if (id !== undefined) pendingTimers.delete(id);
  realClearTimeout(id);
}) as typeof clearTimeout;

beforeEach(() => {
  localStorage.clear();
  // A test that navigates must not decide the path the next one opens on.
  window.history.replaceState(null, '', '/');
  Object.defineProperty(window, 'innerWidth', {
    configurable: true,
    writable: true,
    value: 1024,
  });
  // jsdom has no matchMedia; the default matches nothing, so tests start on
  // desktop in the light theme and can override the stub when they need to.
  vi.stubGlobal(
    'matchMedia',
    vi.fn().mockImplementation((query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })),
  );
  vi.stubGlobal('ResizeObserver', ResizeObserverStub);
});

afterEach(() => {
  // Sonner keeps its toast queue between mounts; one test's toast must not
  // show up in the next.
  toast.dismiss();
  cleanup();
  // Nothing a test scheduled may run once it has finished.
  for (const id of pendingTimers) realClearTimeout(id);
  pendingTimers.clear();
  document.documentElement.classList.remove('dark');
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});
