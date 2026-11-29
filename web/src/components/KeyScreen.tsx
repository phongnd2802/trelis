import { useState, type FormEvent } from 'react';

import { describeError, getMe } from '../api/client';
import { saveApiKey } from '../storage';
import type { Principal } from '../types';

interface KeyScreenProps {
  onAuthorized: (key: string, principal: Principal) => void;
  message?: string;
}

/**
 * KeyScreen validates an API key with GET /me and stores it for this browser.
 */
export function KeyScreen({ onAuthorized, message = '' }: KeyScreenProps) {
  const [key, setKey] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const trimmed = key.trim();
    if (!trimmed) {
      setError('Enter an API key.');
      return;
    }

    setBusy(true);
    setError('');
    try {
      const principal = await getMe(trimmed);
      saveApiKey(trimmed);
      onAuthorized(trimmed, principal);
    } catch (err) {
      setError(describeError(err));
    } finally {
      setBusy(false);
    }
  }

  const shownMessage = error || message;

  return (
    <main className="key-screen">
      <section className="key-card">
        <h1>Trelis</h1>
        <p>Ask questions across the Documents you can read.</p>
        <form onSubmit={handleSubmit}>
          <label htmlFor="api-key">API key</label>
          <input
            id="api-key"
            type="password"
            value={key}
            autoComplete="off"
            onChange={(event) => setKey(event.target.value)}
          />
          <button type="submit" disabled={busy}>
            {busy ? 'Checking…' : 'Continue'}
          </button>
        </form>
        {shownMessage && (
          <p className="error" role="alert">
            {shownMessage}
          </p>
        )}
      </section>
    </main>
  );
}
