import { useState, type FormEvent } from 'react';

import { describeError, getMe } from '../api/client';
import { saveApiKey } from '../storage';
import type { Principal } from '../types';
import { Button } from './ui/button';
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from './ui/card';
import { Input } from './ui/input';
import { Label } from './ui/label';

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
    <main className="flex min-h-svh items-center justify-center bg-muted/30 p-6">
      <Card className="w-full max-w-md">
        <CardHeader>
          <CardTitle>
            <h1 className="text-2xl">Trelis</h1>
          </CardTitle>
          <CardDescription>Ask questions across the Documents you can read.</CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <form className="space-y-4" onSubmit={handleSubmit}>
            <div className="space-y-2">
              <Label htmlFor="api-key">API key</Label>
              <Input
                id="api-key"
                type="password"
                value={key}
                autoComplete="off"
                onChange={(event) => setKey(event.target.value)}
              />
            </div>
            <Button type="submit" className="w-full" disabled={busy}>
              {busy ? 'Checking…' : 'Continue'}
            </Button>
          </form>
          {shownMessage && (
            <p className="text-sm text-destructive" role="alert">
              {shownMessage}
            </p>
          )}
        </CardContent>
      </Card>
    </main>
  );
}
