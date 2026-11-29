// The API key is per browser, so it lives in localStorage rather than the
// app's state; sign-out and any 401 clear it.
const API_KEY = 'trelis.apiKey';

/** Reads the stored API key, or null when none is stored or storage is unavailable. */
export function readApiKey(): string | null {
  try {
    return localStorage.getItem(API_KEY);
  } catch {
    return null;
  }
}

/** Stores the API key for this browser; storage may be unavailable, so the session still works in memory. */
export function saveApiKey(key: string): void {
  try {
    localStorage.setItem(API_KEY, key);
  } catch {
    // Storage may be unavailable; the key still works for this session.
  }
}

/** Removes the stored API key; called on sign-out and on any 401. */
export function clearApiKey(): void {
  try {
    localStorage.removeItem(API_KEY);
  } catch {
    // Storage may be unavailable; there is nothing to clear.
  }
}
