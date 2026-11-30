import { act, renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { deferred, jsonResponse, stubFetch } from '../test/http';
import type { MCPServer, MCPServerAuth } from '../types';
import { useMcpConnect } from './useMcpConnect';

type ServerOverrides = Omit<Partial<MCPServer>, 'auth'> & {
  auth?: Partial<MCPServerAuth>;
};

function makeServer(overrides: ServerOverrides = {}): MCPServer {
  const { auth, ...rest } = overrides;
  return {
    name: 'oauth-docs',
    source: 'api',
    transport: 'http',
    url: 'https://mcp.example.com/mcp',
    timeout: '30s',
    tools: ['search'],
    offered_tools: [],
    status: 'not_connected',
    missing_tools: [],
    last_error: null,
    ...rest,
    auth: {
      kind: 'oauth',
      header_value_set: false,
      client_secret_set: false,
      oauth_connected: false,
      ...auth,
    },
  };
}

interface FakeTab {
  opener: Window | null;
  close: ReturnType<typeof vi.fn>;
  location: { href: string };
}

function fakeTab(): FakeTab {
  return { opener: window, close: vi.fn(), location: { href: '' } };
}

interface ApiOptions {
  connect?: () => Response | Promise<Response>;
  list?: () => Response | Promise<Response>;
}

function stubApi(options: ApiOptions = {}) {
  const fetchMock = stubFetch();
  fetchMock.mockImplementation((input: unknown, init?: RequestInit) => {
    const url = String(input);
    const method = init?.method ?? 'GET';
    if (method === 'POST' && url.endsWith('/oauth/connect')) {
      return Promise.resolve(
        options.connect?.() ??
          jsonResponse({
            success: true,
            data: { authorization_url: 'https://auth.example.com/authorize' },
          }),
      );
    }
    if (method === 'GET' && url === '/api/mcp-servers') {
      return Promise.resolve(
        options.list?.() ?? jsonResponse({ success: true, data: [] }),
      );
    }
    return Promise.reject(new Error(`unexpected fetch: ${method} ${url}`));
  });
  return fetchMock;
}

function listOf(...servers: MCPServer[]): Response {
  return jsonResponse({ success: true, data: servers });
}

function connectedAt(): Response {
  return jsonResponse({
    success: true,
    data: { authorization_url: 'https://auth.example.com/authorize' },
  });
}

function renderConnect() {
  const onUnauthorized = vi.fn();
  const onServers = vi.fn();
  const onConnected = vi.fn();
  const view = renderHook(() =>
    useMcpConnect({
      apiKey: 'secret',
      onUnauthorized,
      onServers,
      onConnected,
    }),
  );
  return { ...view, onUnauthorized, onServers, onConnected };
}

async function flush() {
  await act(async () => {
    await Promise.resolve();
  });
}

async function flushTimers() {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
}

async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

afterEach(() => {
  vi.useRealTimers();
});

describe('useMcpConnect', () => {
  it('opens a blank tab synchronously and navigates it to the URL', async () => {
    stubApi();
    const tab = fakeTab();
    const open = vi.spyOn(window, 'open').mockReturnValue(tab as unknown as Window);
    const { result } = renderConnect();
    const server = makeServer();

    act(() => {
      result.current.startConnect(server);
    });

    expect(open).toHaveBeenCalledWith('', '_blank');
    expect(tab.opener).toBeNull();
    expect(tab.location.href).toBe('');
    expect(result.current.notices[server.name].kind).toBe('waiting');

    await flush();

    expect(tab.location.href).toBe('https://auth.example.com/authorize');
    const notice = result.current.notices[server.name];
    expect(notice.kind).toBe('waiting');
    expect(notice.kind === 'waiting' ? notice.link : undefined).toBeUndefined();
  });

  it('shows the consent link when the browser blocks the tab', async () => {
    stubApi();
    vi.spyOn(window, 'open').mockReturnValue(null);
    const { result } = renderConnect();
    const server = makeServer();

    act(() => {
      result.current.startConnect(server);
    });
    await flush();

    const notice = result.current.notices[server.name];
    expect(notice.kind).toBe('waiting');
    expect(notice.kind === 'waiting' ? notice.link : undefined).toBe(
      'https://auth.example.com/authorize',
    );
  });

  it('closes the tab when the connect call fails', async () => {
    stubApi({
      connect: () =>
        jsonResponse(
          {
            success: false,
            error: { code: 1011, message: 'MCP server could not be reached: transport' },
          },
          502,
        ),
    });
    const tab = fakeTab();
    vi.spyOn(window, 'open').mockReturnValue(tab as unknown as Window);
    const { result } = renderConnect();
    const server = makeServer();

    act(() => {
      result.current.startConnect(server);
    });
    await flush();

    expect(tab.close).toHaveBeenCalledTimes(1);
    expect(result.current.notices[server.name]).toEqual({
      kind: 'failed',
      message: 'MCP server could not be reached: transport',
    });
  });

  it('closes the tab and refreshes when the stored token is accepted', async () => {
    stubApi({
      connect: () =>
        jsonResponse({ success: true, data: { status: 'connected' } }),
    });
    const tab = fakeTab();
    vi.spyOn(window, 'open').mockReturnValue(tab as unknown as Window);
    const { result, onConnected } = renderConnect();
    const server = makeServer();

    act(() => {
      result.current.startConnect(server);
    });
    await flush();

    expect(tab.close).toHaveBeenCalledTimes(1);
    expect(result.current.notices[server.name]).toBeUndefined();
    expect(onConnected).toHaveBeenCalledTimes(1);
  });

  it('says when the API returned no authorization URL and closes the tab', async () => {
    stubApi({
      connect: () => jsonResponse({ success: true, data: {} }),
    });
    const tab = fakeTab();
    vi.spyOn(window, 'open').mockReturnValue(tab as unknown as Window);
    const { result } = renderConnect();
    const server = makeServer();

    act(() => {
      result.current.startConnect(server);
    });
    await flush();

    expect(tab.close).toHaveBeenCalledTimes(1);
    expect(result.current.notices[server.name]).toEqual({
      kind: 'failed',
      message: 'The API did not return an authorization URL.',
    });
  });

  it('polls and settles when the status changes to connected', async () => {
    vi.useFakeTimers();
    stubApi({ connect: connectedAt, list: () => listOf(makeServer({ status: 'connected' })) });
    const tab = fakeTab();
    vi.spyOn(window, 'open').mockReturnValue(tab as unknown as Window);
    const { result, onServers } = renderConnect();

    act(() => {
      result.current.startConnect(makeServer());
    });
    await flushTimers();
    await advance(3000);

    expect(result.current.notices['oauth-docs']).toBeUndefined();
    expect(onServers).toHaveBeenCalledWith([makeServer({ status: 'connected' })]);
    expect(tab.close).toHaveBeenCalledTimes(1);
  });

  it('keeps waiting when a failed server reports the same error again', async () => {
    vi.useFakeTimers();
    const failure = { cause: 'timeout' as const };
    const start = makeServer({ status: 'failed', last_error: failure });
    const changed = makeServer({
      status: 'failed',
      last_error: { cause: 'transport' },
    });
    let calls = 0;
    stubApi({
      connect: connectedAt,
      list: () => {
        calls += 1;
        return listOf(calls === 1 ? start : changed);
      },
    });
    vi.spyOn(window, 'open').mockReturnValue(fakeTab() as unknown as Window);
    const { result } = renderConnect();

    act(() => {
      result.current.startConnect(start);
    });
    await flushTimers();
    await advance(3000);

    expect(result.current.notices['oauth-docs']).toEqual({
      kind: 'waiting',
      since: expect.any(Number),
      fromStatus: 'failed',
      fromFailure: failure,
    });

    await advance(3000);

    expect(result.current.notices['oauth-docs']).toEqual({
      kind: 'failed',
      message: 'The server could not be reached.',
    });
  });

  it('keeps waiting when a connected server reports connected on the first poll', async () => {
    vi.useFakeTimers();
    const start = makeServer({ status: 'connected' });
    stubApi({ connect: connectedAt, list: () => listOf(start) });
    vi.spyOn(window, 'open').mockReturnValue(fakeTab() as unknown as Window);
    const { result } = renderConnect();

    act(() => {
      result.current.startConnect(start);
    });
    await flushTimers();
    await advance(3000);

    expect(result.current.notices['oauth-docs'].kind).toBe('waiting');
  });

  it.each([
    ['failed', { cause: 'transport' as const }, 'The server could not be reached.'],
    ['conflict', null, 'The connection failed.'],
    [
      'needs_reconnect',
      { cause: 'needs_reconnect' as const },
      'The server needs reconnecting.',
    ],
  ] as const)(
    'settles a changed %s status as a failure',
    async (status, lastError, message) => {
      vi.useFakeTimers();
      stubApi({
        connect: connectedAt,
        list: () => listOf(makeServer({ status, last_error: lastError })),
      });
      vi.spyOn(window, 'open').mockReturnValue(fakeTab() as unknown as Window);
      const { result } = renderConnect();

      act(() => {
        result.current.startConnect(makeServer());
      });
      await flushTimers();
      await advance(3000);

      expect(result.current.notices['oauth-docs']).toEqual({
        kind: 'failed',
        message,
      });
    },
  );

  it('settles a server that was removed elsewhere and stops polling', async () => {
    vi.useFakeTimers();
    let calls = 0;
    stubApi({
      connect: connectedAt,
      list: () => {
        calls += 1;
        return listOf();
      },
    });
    const tab = fakeTab();
    vi.spyOn(window, 'open').mockReturnValue(tab as unknown as Window);
    const { result, onServers } = renderConnect();

    act(() => {
      result.current.startConnect(makeServer());
    });
    await flushTimers();
    await advance(3000);

    expect(result.current.notices['oauth-docs']).toEqual({
      kind: 'failed',
      message: 'The server was removed.',
    });
    expect(onServers).toHaveBeenCalledWith([]);
    expect(tab.close).toHaveBeenCalledTimes(1);
    const callsAtSettle = calls;

    await advance(30_000);
    expect(calls).toBe(callsAtSettle);
  });

  it('times out after ten minutes and stops polling', async () => {
    vi.useFakeTimers();
    let calls = 0;
    const server = makeServer();
    stubApi({
      connect: connectedAt,
      list: () => {
        calls += 1;
        return listOf(server);
      },
    });
    const tab = fakeTab();
    vi.spyOn(window, 'open').mockReturnValue(tab as unknown as Window);
    const { result } = renderConnect();

    act(() => {
      result.current.startConnect(server);
    });
    await flushTimers();
    await advance(10 * 60 * 1000);

    expect(result.current.notices['oauth-docs']).toEqual({ kind: 'timed-out' });
    expect(tab.close).toHaveBeenCalledTimes(1);
    const callsAtTimeout = calls;

    await advance(60_000);
    expect(calls).toBe(callsAtTimeout);
  });

  it('stops polling and signs out when a poll answers 401', async () => {
    vi.useFakeTimers();
    let calls = 0;
    stubApi({
      connect: connectedAt,
      list: () => {
        calls += 1;
        return jsonResponse({ error: 'invalid API key' }, 401);
      },
    });
    const tab = fakeTab();
    vi.spyOn(window, 'open').mockReturnValue(tab as unknown as Window);
    const { result, onUnauthorized } = renderConnect();

    act(() => {
      result.current.startConnect(makeServer());
    });
    await flushTimers();
    await advance(3000);

    expect(onUnauthorized).toHaveBeenCalledTimes(1);
    expect(tab.close).toHaveBeenCalledTimes(1);
    const callsAtSignOut = calls;

    await advance(30_000);
    expect(calls).toBe(callsAtSignOut);
  });

  it('retries after a failed poll', async () => {
    vi.useFakeTimers();
    let calls = 0;
    stubApi({
      connect: connectedAt,
      list: () => {
        calls += 1;
        if (calls === 1) throw new Error('network');
        return listOf(makeServer({ status: 'connected' }));
      },
    });
    vi.spyOn(window, 'open').mockReturnValue(fakeTab() as unknown as Window);
    const { result } = renderConnect();

    act(() => {
      result.current.startConnect(makeServer());
    });
    await flushTimers();
    await advance(3000);

    expect(result.current.notices['oauth-docs'].kind).toBe('waiting');

    await advance(3000);

    expect(result.current.notices['oauth-docs']).toBeUndefined();
  });

  it('closes the tab and ignores the connect answer after unmount', async () => {
    const read = deferred<Response>();
    stubApi({ connect: () => read.promise });
    const tab = fakeTab();
    vi.spyOn(window, 'open').mockReturnValue(tab as unknown as Window);
    const { result, unmount, onServers, onConnected } = renderConnect();

    act(() => {
      result.current.startConnect(makeServer());
    });
    unmount();
    expect(tab.close).toHaveBeenCalledTimes(1);

    await act(async () => {
      read.resolve(connectedAt());
      await Promise.resolve();
    });

    expect(tab.location.href).toBe('');
    expect(onServers).not.toHaveBeenCalled();
    expect(onConnected).not.toHaveBeenCalled();
  });

  it('drops a poll that finishes after unmount', async () => {
    vi.useFakeTimers();
    const read = deferred<Response>();
    stubApi({ connect: connectedAt, list: () => read.promise });
    vi.spyOn(window, 'open').mockReturnValue(fakeTab() as unknown as Window);
    const { result, unmount, onServers } = renderConnect();

    act(() => {
      result.current.startConnect(makeServer());
    });
    await flushTimers();
    await advance(3000);

    unmount();
    await act(async () => {
      read.resolve(listOf(makeServer({ status: 'connected' })));
      await Promise.resolve();
    });

    expect(onServers).not.toHaveBeenCalled();
  });
});
