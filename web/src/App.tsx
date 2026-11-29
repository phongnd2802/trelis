import { useCallback, useEffect, useState } from 'react';

import { describeError, getMe, isUnauthorized } from './api/client';
import { AskScreen } from './components/AskScreen';
import { KeyScreen } from './components/KeyScreen';
import { clearApiKey, readApiKey } from './storage';
import { useTheme } from './theme';
import type { Principal } from './types';

const EXPIRED_KEY = 'Your API key is no longer valid. Enter it again.';

/**
 * App restores a stored API key, asks for one when needed, and renders the Ask
 * screen once the Principal is known.
 */
export function App() {
  // Keep the theme applied on every screen.
  useTheme();
  const [apiKey, setApiKey] = useState<string | null>(() => readApiKey());
  const [principal, setPrincipal] = useState<Principal | null>(null);
  const [checking, setChecking] = useState(() => readApiKey() !== null);
  const [message, setMessage] = useState('');

  const signOut = useCallback((notice: string) => {
    clearApiKey();
    setApiKey(null);
    setPrincipal(null);
    setMessage(notice);
  }, []);

  useEffect(() => {
    const key = readApiKey();
    if (!key) {
      setChecking(false);
      return;
    }

    let cancelled = false;
    getMe(key)
      .then((me) => {
        if (cancelled) return;
        setPrincipal(me);
        setChecking(false);
      })
      .catch((err: unknown) => {
        if (cancelled) return;
        if (isUnauthorized(err)) {
          signOut(EXPIRED_KEY);
        } else {
          setMessage(describeError(err));
        }
        setChecking(false);
      });

    return () => {
      cancelled = true;
    };
  }, [signOut]);

  const handleAuthorized = useCallback((key: string, me: Principal) => {
    setApiKey(key);
    setPrincipal(me);
    setMessage('');
  }, []);

  const handleSignOut = useCallback(() => {
    signOut('');
  }, [signOut]);

  const handleUnauthorized = useCallback(() => {
    signOut(EXPIRED_KEY);
  }, [signOut]);

  if (apiKey && checking) {
    return (
      <p className="flex min-h-svh items-center justify-center text-muted-foreground">
        Checking your key…
      </p>
    );
  }
  if (apiKey && principal) {
    return (
      <AskScreen
        apiKey={apiKey}
        principalName={principal.name}
        onSignOut={handleSignOut}
        onUnauthorized={handleUnauthorized}
      />
    );
  }
  return <KeyScreen onAuthorized={handleAuthorized} message={message} />;
}
