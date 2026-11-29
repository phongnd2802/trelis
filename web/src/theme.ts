import { useSyncExternalStore } from 'react';

/** ThemeChoice is the theme the user picked, or "system" to follow the OS. */
export type ThemeChoice = 'system' | 'light' | 'dark';

/** ResolvedTheme is the theme actually applied to the document. */
export type ResolvedTheme = 'light' | 'dark';

interface ThemeState {
  theme: ThemeChoice;
  resolvedTheme: ResolvedTheme;
}

const STORAGE_KEY = 'trelis.theme';
const DARK_QUERY = '(prefers-color-scheme: dark)';

// Keep this stored-value check in sync with the inline script in index.html.
/** isThemeChoice reports whether value is one of the stored theme choices. */
export function isThemeChoice(value: unknown): value is ThemeChoice {
  return value === 'system' || value === 'light' || value === 'dark';
}

let state: ThemeState = { theme: 'system', resolvedTheme: 'light' };
let loaded = false;
let query: MediaQueryList | null = null;
let mediaListener: (() => void) | null = null;
const listeners = new Set<() => void>();

function readStoredTheme(): ThemeChoice {
  try {
    const stored = localStorage.getItem(STORAGE_KEY);
    if (isThemeChoice(stored)) return stored;
  } catch {
    // Storage may be unavailable; follow the system theme instead.
  }
  return 'system';
}

function computeState(theme: ThemeChoice): ThemeState {
  const resolvedTheme: ResolvedTheme =
    theme === 'system' ? (query?.matches ? 'dark' : 'light') : theme;
  return { theme, resolvedTheme };
}

function applyTheme(): void {
  document.documentElement.classList.toggle('dark', state.resolvedTheme === 'dark');
}

function update(nextTheme: ThemeChoice): void {
  const previous = state;
  state = computeState(nextTheme);
  applyTheme();
  if (state.theme !== previous.theme || state.resolvedTheme !== previous.resolvedTheme) {
    for (const listener of listeners) listener();
  }
}

function ensureLoaded(): void {
  if (loaded) return;
  loaded = true;
  query = window.matchMedia(DARK_QUERY);
  state = computeState(readStoredTheme());
}

function subscribe(listener: () => void): () => void {
  ensureLoaded();
  listeners.add(listener);
  applyTheme();

  if (!mediaListener) {
    mediaListener = () => update(state.theme);
    query?.addEventListener('change', mediaListener);
  }

  return () => {
    listeners.delete(listener);
    if (listeners.size === 0) {
      if (mediaListener) query?.removeEventListener('change', mediaListener);
      mediaListener = null;
      query = null;
      loaded = false;
    }
  };
}

function getSnapshot(): ThemeState {
  ensureLoaded();
  return state;
}

function setTheme(next: ThemeChoice): void {
  ensureLoaded();
  try {
    localStorage.setItem(STORAGE_KEY, next);
  } catch {
    // Storage may be unavailable; the choice still applies for this session.
  }
  update(next);
}

/**
 * useTheme returns the chosen theme, the applied theme and a setter. The store
 * lives at module level and applies the dark class to <html>, so every screen
 * follows the system theme without a provider.
 */
export function useTheme(): ThemeState & { setTheme: (theme: ThemeChoice) => void } {
  const snapshot = useSyncExternalStore(subscribe, getSnapshot);
  return { ...snapshot, setTheme };
}
