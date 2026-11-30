import { useCallback, useEffect, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  connectMcpServer,
  describeInlineError,
  isUnauthorized,
  listMcpServers,
} from '../api/client';
import { MCP_STATUS_META, mcpFailureText } from '../mcp';
import type { MCPFailure, MCPServer, MCPServerStatus } from '../types';

const CONNECT_POLL_MS = 3000;
const CONNECT_WAIT_MS = 10 * 60 * 1000;

/** McpConnectNotice is one row's Connect progress. */
export type McpConnectNotice =
  | {
      kind: 'waiting';
      since: number;
      fromStatus: MCPServerStatus;
      fromFailure: MCPFailure | null;
      /** link is the consent URL when the browser blocked the tab. */
      link?: string;
    }
  | { kind: 'timed-out' }
  | { kind: 'failed'; message: string };

/** McpConnectOptions wires the hook to the page and the API. */
export interface McpConnectOptions {
  apiKey: string;
  onUnauthorized: () => void;
  /** onServers receives every poll's fresh server list. */
  onServers: (servers: MCPServer[]) => void;
  /** onConnected runs when the API accepted a stored token without asking. */
  onConnected: () => void;
}

/** McpConnect is the Connect notices and the action that starts a flow. */
export interface McpConnect {
  notices: Record<string, McpConnectNotice>;
  startConnect: (server: MCPServer) => void;
}

type WaitingNotice = Extract<McpConnectNotice, { kind: 'waiting' }>;

function waitingEntries(
  notices: Record<string, McpConnectNotice>,
): Array<[string, WaitingNotice]> {
  return Object.entries(notices).filter(
    (entry): entry is [string, WaitingNotice] => entry[1].kind === 'waiting',
  );
}

function failureKey(failure: MCPFailure | null): string {
  return failure ? `${failure.cause}:${failure.code ?? ''}` : '';
}

/**
 * useMcpConnect follows an OAuth server's consent: it opens a blank tab
 * synchronously, navigates it to the authorization URL, polls every three
 * seconds, and settles only on a status or last-error change.
 */
export function useMcpConnect({
  apiKey,
  onUnauthorized,
  onServers,
  onConnected,
}: McpConnectOptions): McpConnect {
  const [notices, setNotices] = useState<Record<string, McpConnectNotice>>({});
  const live = useRef(true);
  const tabs = useRef(new Map<string, Window>());

  const removeNotice = useCallback((name: string) => {
    setNotices((current) => {
      if (!(name in current)) return current;
      const next = { ...current };
      delete next[name];
      return next;
    });
  }, []);

  const closeTab = useCallback((name: string) => {
    const tab = tabs.current.get(name);
    if (!tab) return;
    tabs.current.delete(name);
    tab.close();
  }, []);

  useEffect(() => {
    live.current = true;
    const open = tabs.current;
    return () => {
      live.current = false;
      for (const tab of open.values()) tab.close();
      open.clear();
    };
  }, []);

  const reportFailure = useCallback(
    (err: unknown, name?: string): boolean => {
      if (isUnauthorized(err)) {
        onUnauthorized();
        return true;
      }
      if (name) {
        setNotices((current) => ({
          ...current,
          [name]: { kind: 'failed', message: describeInlineError(err) },
        }));
      }
      return false;
    },
    [onUnauthorized],
  );

  const startConnect = useCallback(
    (server: MCPServer) => {
      const name = server.name;
      const tab = window.open('', '_blank');
      if (tab) {
        tab.opener = null;
        tabs.current.set(name, tab);
      }
      setNotices((current) => ({
        ...current,
        [name]: {
          kind: 'waiting',
          since: Date.now(),
          fromStatus: server.status,
          fromFailure: server.last_error,
        },
      }));

      void (async () => {
        try {
          const result = await connectMcpServer(apiKey, name);
          if (!live.current) {
            closeTab(name);
            return;
          }
          if (result.status === 'connected') {
            closeTab(name);
            removeNotice(name);
            toast.success(`${name} connected`);
            onConnected();
            return;
          }
          const url = result.authorization_url;
          if (!url) {
            closeTab(name);
            setNotices((current) => ({
              ...current,
              [name]: {
                kind: 'failed',
                message: 'The API did not return an authorization URL.',
              },
            }));
            return;
          }
          if (tab) {
            tab.location.href = url;
            return;
          }
          setNotices((current) => {
            const notice = current[name];
            if (!notice || notice.kind !== 'waiting') return current;
            return { ...current, [name]: { ...notice, link: url } };
          });
        } catch (err) {
          closeTab(name);
          if (!live.current) return;
          reportFailure(err, name);
        }
      })();
    },
    [apiKey, closeTab, onConnected, removeNotice, reportFailure],
  );

  useEffect(() => {
    const waiting = waitingEntries(notices);
    if (waiting.length === 0) return;

    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;

    const expire = (): number => {
      const expired = waiting.filter(
        ([, notice]) => Date.now() - notice.since >= CONNECT_WAIT_MS,
      );
      if (expired.length === 0) return 0;
      for (const [name] of expired) closeTab(name);
      setNotices((current) => {
        const next = { ...current };
        for (const [name] of expired) next[name] = { kind: 'timed-out' };
        return next;
      });
      return expired.length;
    };

    const tick = async () => {
      let list: MCPServer[];
      try {
        list = await listMcpServers(apiKey);
      } catch (err) {
        if (cancelled) return;
        // A list failure names no server, so a non-401 one is retried below.
        if (reportFailure(err)) {
          for (const [name] of waiting) closeTab(name);
          return;
        }
        if (expire() < waiting.length) timer = setTimeout(tick, CONNECT_POLL_MS);
        return;
      }
      if (cancelled) return;
      onServers(list);

      const connected: string[] = [];
      const settled: Record<string, McpConnectNotice> = {};
      for (const [name, notice] of waiting) {
        const server = list.find((item) => item.name === name);
        if (!server) {
          settled[name] = {
            kind: 'failed',
            message: 'The server was removed.',
          };
          continue;
        }
        const changed =
          server.status !== notice.fromStatus ||
          failureKey(server.last_error) !== failureKey(notice.fromFailure);
        if (changed) {
          if (MCP_STATUS_META[server.status].settle === 'success') {
            connected.push(name);
          } else {
            settled[name] = {
              kind: 'failed',
              message: server.last_error
                ? mcpFailureText(server.last_error)
                : 'The connection failed.',
            };
          }
          continue;
        }
        if (Date.now() - notice.since >= CONNECT_WAIT_MS) {
          settled[name] = { kind: 'timed-out' };
        }
      }

      const settledNames = Object.keys(settled);
      if (connected.length > 0 || settledNames.length > 0) {
        for (const name of connected) {
          closeTab(name);
          toast.success(`${name} connected`);
        }
        for (const name of settledNames) closeTab(name);
        setNotices((current) => {
          const next = { ...current };
          for (const name of connected) delete next[name];
          Object.assign(next, settled);
          return next;
        });
      }

      const stillWaiting = waiting.filter(
        ([name]) => !connected.includes(name) && !(name in settled),
      );
      if (stillWaiting.length > 0) {
        timer = setTimeout(tick, CONNECT_POLL_MS);
      }
    };

    timer = setTimeout(tick, CONNECT_POLL_MS);
    return () => {
      cancelled = true;
      if (timer !== undefined) clearTimeout(timer);
    };
  }, [notices, apiKey, onServers, closeTab, reportFailure]);

  return { notices, startConnect };
}
