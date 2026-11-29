import { vi } from 'vitest';

/** SystemTheme is a stubbed prefers-color-scheme query the test can change. */
export interface SystemTheme {
  /** setDark changes the system preference and notifies its listeners. */
  setDark(dark: boolean): void;
}

/** stubSystemTheme installs a matchMedia stub reporting the given system theme. */
export function stubSystemTheme(initiallyDark: boolean): SystemTheme {
  let dark = initiallyDark;
  const listeners = new Set<() => void>();
  const media = {
    get matches() {
      return dark;
    },
    media: '(prefers-color-scheme: dark)',
    onchange: null,
    addEventListener: (_event: string, listener: () => void) => listeners.add(listener),
    removeEventListener: (_event: string, listener: () => void) => listeners.delete(listener),
    addListener: (listener: () => void) => listeners.add(listener),
    removeListener: (listener: () => void) => listeners.delete(listener),
    dispatchEvent: () => true,
  };
  vi.stubGlobal('matchMedia', vi.fn(() => media));

  return {
    setDark(next: boolean) {
      dark = next;
      for (const listener of listeners) listener();
    },
  };
}

/** stubMobileViewport makes the viewport and matchMedia report phone width. */
export function stubMobileViewport(): void {
  Object.defineProperty(window, 'innerWidth', {
    configurable: true,
    writable: true,
    value: 375,
  });
  vi.stubGlobal(
    'matchMedia',
    vi.fn((query: string) => ({
      matches: query.includes('max-width'),
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })),
  );
}
