import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { deferred, jsonResponse, stubFetch } from '../test/http';
import type { MCPServer, MCPServerAuth } from '../types';
import { McpServersPage } from './McpServersPage';

type ServerOverrides = Omit<Partial<MCPServer>, 'auth'> & {
  auth?: Partial<MCPServerAuth>;
};

function makeServer(overrides: ServerOverrides = {}): MCPServer {
  const { auth, ...rest } = overrides;
  return {
    name: 'docs',
    source: 'api',
    transport: 'http',
    url: 'https://mcp.example.com/mcp',
    timeout: '30s',
    tools: ['search'],
    offered_tools: [],
    status: 'connected',
    missing_tools: [],
    last_error: null,
    ...rest,
    auth: {
      kind: 'none',
      header_value_set: false,
      client_secret_set: false,
      oauth_connected: false,
      ...auth,
    },
  };
}

interface ApiOptions {
  list?: () => Response | Promise<Response>;
  onCreate?: (body: Record<string, unknown>) => Response | Promise<Response>;
  onUpdate?: (
    name: string,
    body: Record<string, unknown>,
  ) => Response | Promise<Response>;
  onDelete?: (name: string) => Response | Promise<Response>;
  onTest?: (body: Record<string, unknown>) => Response | Promise<Response>;
  onConnect?: (name: string) => Response | Promise<Response>;
}

function stubApi(options: ApiOptions = {}) {
  const fetchMock = stubFetch();
  let servers: MCPServer[] = [];

  fetchMock.mockImplementation((input: unknown, init?: RequestInit) => {
    const url = String(input);
    const method = init?.method ?? 'GET';
    const body = init?.body ? JSON.parse(String(init.body)) : undefined;

    if (method === 'GET' && url === '/api/mcp-servers') {
      return Promise.resolve(
        options.list?.() ??
          jsonResponse({ success: true, data: servers }),
      );
    }
    if (method === 'POST' && url === '/api/mcp-servers') {
      return Promise.resolve(
        options.onCreate?.(body) ?? jsonResponse({ success: true, data: null }),
      );
    }
    if (method === 'PUT' && url.startsWith('/api/mcp-servers/')) {
      const name = decodeURIComponent(url.slice('/api/mcp-servers/'.length));
      return Promise.resolve(
        options.onUpdate?.(name, body) ??
          jsonResponse({ success: true, data: null }),
      );
    }
    if (method === 'DELETE' && url.startsWith('/api/mcp-servers/')) {
      const name = decodeURIComponent(url.slice('/api/mcp-servers/'.length));
      return Promise.resolve(
        options.onDelete?.(name) ?? jsonResponse(null, 204),
      );
    }
    if (method === 'POST' && url === '/api/mcp-servers/test') {
      return Promise.resolve(
        options.onTest?.(body) ??
          jsonResponse({ success: true, data: { tools: [] } }),
      );
    }
    if (method === 'POST' && url.endsWith('/oauth/connect')) {
      const name = decodeURIComponent(
        url.slice('/api/mcp-servers/'.length, -'/oauth/connect'.length),
      );
      return Promise.resolve(
        options.onConnect?.(name) ??
          jsonResponse({ success: true, data: { status: 'connected' } }),
      );
    }
    return Promise.reject(new Error(`unexpected fetch: ${method} ${url}`));
  });

  return {
    fetchMock,
    setServers(next: MCPServer[]) {
      servers = next;
    },
  };
}

function requests(
  fetchMock: ReturnType<typeof stubFetch>,
  method: string,
): Array<[string, RequestInit]> {
  return fetchMock.mock.calls.filter(
    ([, init]) => (init as RequestInit | undefined)?.method === method,
  ) as Array<[string, RequestInit]>;
}

function renderPage(onUnauthorized = vi.fn()) {
  return render(
    <McpServersPage apiKey="secret" onUnauthorized={onUnauthorized} />,
  );
}

function serverRow(name: string): HTMLElement {
  const row = document.querySelector(`[data-mcp-server="${name}"]`);
  if (!row) throw new Error(`no row for ${name}`);
  return row as HTMLElement;
}

interface FakeTab {
  opener: Window | null;
  close: ReturnType<typeof vi.fn>;
  location: { href: string };
}

function fakeTab(): FakeTab {
  return { opener: window, close: vi.fn(), location: { href: '' } };
}

beforeEach(() => {
  window.history.replaceState(null, '', '/mcp-servers');
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe('McpServersPage', () => {
  it('lists servers with their source, status, tools and classified error', async () => {
    const servers = [
      makeServer({
        name: 'yaml-docs',
        source: 'config',
        transport: 'stdio',
        url: undefined,
        tools: ['search'],
      }),
      makeServer({
        name: 'broken',
        status: 'failed',
        missing_tools: ['gone'],
        tools: ['search', 'gone'],
        last_error: { cause: 'server_error', code: -32000 },
      }),
      makeServer({
        name: 'oauth-docs',
        status: 'needs_reconnect',
        auth: {
          kind: 'oauth',
          client_id: 'client-1',
          client_secret_set: true,
          oauth_connected: true,
        },
      }),
    ];
    stubApi({ list: () => jsonResponse({ success: true, data: servers }) });

    renderPage();

    expect(await screen.findByText('yaml-docs')).toBeInTheDocument();
    expect(screen.getByText('Config')).toBeInTheDocument();
    expect(screen.getByText(/stdio/)).toBeInTheDocument();
    expect(screen.getByText('Edited in config/trelis.yaml')).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: 'Edit yaml-docs' }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: 'Delete yaml-docs' }),
    ).not.toBeInTheDocument();

    expect(screen.getByText('Failed')).toBeInTheDocument();
    expect(
      screen.getByText(/The server answered with an error\. \(code -32000\)/),
    ).toBeInTheDocument();
    expect(screen.getAllByText(/not offered/).length).toBeGreaterThan(0);

    expect(screen.getByText('Needs reconnecting')).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: 'Reconnect oauth-docs' }),
    ).toBeInTheDocument();
  });

  it('offers Connect only on the OAuth statuses that need it', async () => {
    const servers = [
      makeServer({
        name: 'connected-oauth',
        status: 'connected',
        auth: { kind: 'oauth', oauth_connected: true },
      }),
      makeServer({
        name: 'failed-oauth',
        status: 'failed',
        last_error: { cause: 'transport' },
        auth: { kind: 'oauth' },
      }),
      makeServer({
        name: 'reconnect-oauth',
        status: 'needs_reconnect',
        auth: { kind: 'oauth', oauth_connected: true },
      }),
      makeServer({
        name: 'new-oauth',
        status: 'not_connected',
        auth: { kind: 'oauth' },
      }),
      makeServer({ name: 'header-docs', auth: { kind: 'header', header_value_set: true } }),
    ];
    stubApi({ list: () => jsonResponse({ success: true, data: servers }) });

    renderPage();
    await screen.findByText('connected-oauth');

    expect(
      screen.queryByRole('button', { name: 'Reconnect connected-oauth' }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: 'Connect failed-oauth' }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: 'Reconnect reconnect-oauth' }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: 'Connect new-oauth' }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: /Connect header-docs/ }),
    ).not.toBeInTheDocument();
  });

  it('adds a server after testing its connection and ticking a tool', async () => {
    const created = makeServer({
      name: 'new-docs',
      tools: ['fetch'],
      offered_tools: [
        { name: 'fetch', description: 'Fetch a page' },
        { name: 'search', description: 'Search the docs' },
      ],
    });
    let createdBody: Record<string, unknown> | undefined;
    const { fetchMock, setServers } = stubApi({
      onCreate: (body) => {
        createdBody = body;
        setServers([created]);
        return jsonResponse({ success: true, data: created }, 201);
      },
      onTest: () =>
        jsonResponse({
          success: true,
          data: {
            tools: [
              { name: 'search', description: 'Search the docs' },
              { name: 'fetch', description: 'Fetch a page' },
            ],
          },
        }),
    });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('No MCP servers yet. Add one to offer its tools.');
    await user.click(screen.getByRole('button', { name: 'Add server' }));
    await user.type(screen.getByLabelText('Name'), 'new-docs');
    await user.type(
      screen.getByLabelText('URL'),
      'https://mcp.example.com/mcp',
    );
    await user.click(screen.getByRole('button', { name: 'Test connection' }));

    expect(await screen.findByText('Search the docs')).toBeInTheDocument();
    await user.click(screen.getByRole('checkbox', { name: 'fetch' }));
    await user.click(screen.getByRole('button', { name: 'Save' }));

    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Add MCP server' }),
      ).not.toBeInTheDocument(),
    );
    expect(createdBody).toEqual({
      name: 'new-docs',
      url: 'https://mcp.example.com/mcp',
      tools: ['fetch'],
      auth: { kind: 'none' },
    });
    expect(createdBody).not.toHaveProperty('timeout');
    expect(await screen.findByText('new-docs')).toBeInTheDocument();
    expect(
      requests(fetchMock, 'POST').some(([url]) => url === '/api/mcp-servers'),
    ).toBe(true);
  });

  it('keeps allow-listed tools ticked, marks a missing one and hides Test for OAuth', async () => {
    const server = makeServer({ name: 'docs', tools: ['search', 'gone'] });
    stubApi({
      list: () => jsonResponse({ success: true, data: [server] }),
      onTest: () =>
        jsonResponse({
          success: true,
          data: { tools: [{ name: 'search', description: 'Search docs' }] },
        }),
    });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('docs');
    await user.click(screen.getByRole('button', { name: 'Edit docs' }));
    await user.click(screen.getByRole('button', { name: 'Test connection' }));

    expect(await screen.findByRole('checkbox', { name: 'search' })).toBeChecked();
    expect(screen.getByText('Selected but not offered')).toBeInTheDocument();
    expect(screen.getAllByText(/gone/).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/not offered/).length).toBeGreaterThan(0);

    await user.click(screen.getByRole('radio', { name: 'OAuth' }));
    expect(
      screen.queryByRole('button', { name: 'Test connection' }),
    ).not.toBeInTheDocument();
  });

  it('says Connect first for an OAuth server that is not connected', async () => {
    const server = makeServer({
      name: 'oauth-docs',
      status: 'not_connected',
      auth: { kind: 'oauth', oauth_connected: false },
    });
    stubApi({ list: () => jsonResponse({ success: true, data: [server] }) });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('oauth-docs');
    await user.click(screen.getByRole('button', { name: 'Edit oauth-docs' }));

    expect(
      screen.getByText('Connect first to list the tools.'),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: 'Test connection' }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByPlaceholderText('Add tool by name'),
    ).toBeInTheDocument();
  });

  it('uses a connected server offered tools as the pickable list', async () => {
    const server = makeServer({
      name: 'docs',
      tools: ['search'],
      offered_tools: [
        { name: 'fetch', description: 'Fetch a page' },
        { name: 'search', description: 'Search docs' },
      ],
    });
    stubApi({ list: () => jsonResponse({ success: true, data: [server] }) });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('docs');
    await user.click(screen.getByRole('button', { name: 'Edit docs' }));

    expect(screen.getByRole('checkbox', { name: 'search' })).toBeChecked();
    expect(screen.getByRole('checkbox', { name: 'fetch' })).not.toBeChecked();
    expect(screen.getByText('Fetch a page')).toBeInTheDocument();
    expect(
      screen.queryByText('Test the connection to list the tools this server offers.'),
    ).not.toBeInTheDocument();
  });

  it('keeps a stored header secret when the edit does not replace it', async () => {
    const server = makeServer({
      name: 'header-docs',
      auth: {
        kind: 'header',
        header_name: 'X-API-Key',
        header_value_set: true,
      },
    });
    let updated: Record<string, unknown> | undefined;
    const { setServers } = stubApi({
      list: () => jsonResponse({ success: true, data: [server] }),
      onUpdate: (_name, body) => {
        updated = body;
        const next = makeServer({ ...server, timeout: String(body.timeout) });
        setServers([next]);
        return jsonResponse({ success: true, data: next });
      },
    });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('header-docs');
    await user.click(screen.getByRole('button', { name: 'Edit header-docs' }));

    expect(screen.getByText('Secret set')).toBeInTheDocument();
    expect(screen.queryByLabelText('Header secret')).not.toBeInTheDocument();
    expect(
      screen.getByText('Testing needs the secret entered again.'),
    ).toBeInTheDocument();

    const timeout = screen.getByLabelText('Timeout');
    await user.clear(timeout);
    await user.type(timeout, '45s');
    await user.click(screen.getByRole('button', { name: 'Save' }));

    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit MCP server' }),
      ).not.toBeInTheDocument(),
    );
    expect(updated?.auth).toEqual({
      kind: 'header',
      header_name: 'X-API-Key',
    });
    expect(updated?.auth).not.toHaveProperty('header_value');
    expect(updated?.timeout).toBe('45s');
  });

  it('requires the header secret again when the URL changes', async () => {
    const server = makeServer({
      name: 'header-docs',
      url: 'https://old.example.com/mcp',
      auth: {
        kind: 'header',
        header_name: 'X-API-Key',
        header_value_set: true,
      },
    });
    let updated: Record<string, unknown> | undefined;
    const { fetchMock, setServers } = stubApi({
      list: () => jsonResponse({ success: true, data: [server] }),
      onUpdate: (_name, body) => {
        updated = body;
        const next = makeServer({
          ...server,
          url: String(body.url),
          tools: body.tools as string[],
        });
        setServers([next]);
        return jsonResponse({ success: true, data: next });
      },
    });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('header-docs');
    await user.click(screen.getByRole('button', { name: 'Edit header-docs' }));
    const url = screen.getByLabelText('URL');
    await user.clear(url);
    await user.type(url, 'https://new.example.com/mcp');

    expect(
      await screen.findByText(
        'The URL changed. Enter the header secret again.',
      ),
    ).toBeInTheDocument();
    const secret = screen.getByLabelText('Header secret');

    await user.click(screen.getByRole('button', { name: 'Save' }));
    expect(requests(fetchMock, 'PUT')).toHaveLength(0);
    expect(screen.getByRole('alert')).toHaveTextContent(
      'Enter the header secret again',
    );

    await user.type(secret, 'new-secret');
    await user.click(screen.getByRole('button', { name: 'Save' }));

    await waitFor(() => expect(updated).toBeDefined());
    expect(updated?.auth).toMatchObject({
      kind: 'header',
      header_name: 'X-API-Key',
      header_value: 'new-secret',
    });
  });

  it('shows the API message for a rejected save and a generic one otherwise', async () => {
    let attempt = 0;
    stubApi({
      onCreate: () => {
        attempt += 1;
        if (attempt === 1) {
          return jsonResponse(
            {
              success: false,
              error: { code: 1003, message: 'MCP server "docs" already exists' },
            },
            409,
          );
        }
        return jsonResponse(
          {
            success: false,
            error: { code: 1007, message: 'Internal server error' },
          },
          500,
        );
      },
    });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('No MCP servers yet. Add one to offer its tools.');
    await user.click(screen.getByRole('button', { name: 'Add server' }));
    await user.type(screen.getByLabelText('Name'), 'docs');
    await user.type(screen.getByLabelText('URL'), 'https://mcp.example.com/mcp');
    await user.type(screen.getByPlaceholderText('Add tool by name'), 'search{Enter}');

    await user.click(screen.getByRole('button', { name: 'Save' }));
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'MCP server "docs" already exists',
    );

    await user.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() =>
      expect(screen.getByRole('alert')).toHaveTextContent(
        'Something went wrong. Please try again.',
      ),
    );
    expect(screen.getByRole('alert')).not.toHaveTextContent(
      'Internal server error',
    );
  });

  it('never renders a saved secret when the edit is reopened', async () => {
    let stored: MCPServer | null = null;
    stubApi({
      onCreate: (body) => {
        stored = makeServer({
          name: String(body.name),
          tools: body.tools as string[],
          auth: {
            kind: 'header',
            header_name: 'X-API-Key',
            header_value_set: true,
          },
        });
        return jsonResponse({ success: true, data: stored }, 201);
      },
      list: () =>
        jsonResponse({ success: true, data: stored ? [stored] : [] }),
    });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('No MCP servers yet. Add one to offer its tools.');
    await user.click(screen.getByRole('button', { name: 'Add server' }));
    await user.type(screen.getByLabelText('Name'), 'header-docs');
    await user.type(screen.getByLabelText('URL'), 'https://mcp.example.com/mcp');
    await user.click(screen.getByRole('radio', { name: 'Static header' }));
    await user.type(screen.getByLabelText('Header name'), 'X-API-Key');
    await user.type(screen.getByLabelText('Header secret'), 'hunter2');
    await user.type(screen.getByPlaceholderText('Add tool by name'), 'search{Enter}');
    await user.click(screen.getByRole('button', { name: 'Save' }));

    await screen.findByText('header-docs');
    expect(screen.queryByText('hunter2')).not.toBeInTheDocument();
    expect(screen.queryByDisplayValue('hunter2')).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Edit header-docs' }));
    expect(await screen.findByText('Secret set')).toBeInTheDocument();
    expect(screen.queryByText('hunter2')).not.toBeInTheDocument();
    expect(screen.queryByDisplayValue('hunter2')).not.toBeInTheDocument();
    expect(screen.queryByLabelText('Header secret')).not.toBeInTheDocument();
  });

  it('validates the timeout before saving', async () => {
    const { fetchMock } = stubApi();
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('No MCP servers yet. Add one to offer its tools.');
    await user.click(screen.getByRole('button', { name: 'Add server' }));
    await user.type(screen.getByLabelText('Name'), 'docs');
    await user.type(screen.getByLabelText('URL'), 'https://mcp.example.com/mcp');
    await user.type(screen.getByLabelText('Timeout'), 'banana');
    await user.type(screen.getByPlaceholderText('Add tool by name'), 'search{Enter}');
    await user.click(screen.getByRole('button', { name: 'Save' }));

    expect(screen.getByRole('alert')).toHaveTextContent(
      'Timeout must be a Go duration such as 30s.',
    );
    expect(requests(fetchMock, 'POST')).toHaveLength(0);
  });

  it('rejects a name or tool with a double underscore', async () => {
    const { fetchMock } = stubApi();
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('No MCP servers yet. Add one to offer its tools.');
    await user.click(screen.getByRole('button', { name: 'Add server' }));
    await user.type(screen.getByLabelText('Name'), 'bad__name');
    await user.type(screen.getByLabelText('URL'), 'https://mcp.example.com/mcp');
    await user.type(screen.getByPlaceholderText('Add tool by name'), 'search{Enter}');
    await user.click(screen.getByRole('button', { name: 'Save' }));

    expect(screen.getByRole('alert')).toHaveTextContent(
      'A server name uses letters, numbers, _ or -, with no __.',
    );
    expect(requests(fetchMock, 'POST')).toHaveLength(0);

    const name = screen.getByLabelText('Name');
    await user.clear(name);
    await user.type(name, 'good-name');
    await user.type(
      screen.getByPlaceholderText('Add tool by name'),
      'bad__tool{Enter}',
    );
    expect(
      screen.getByText(
        'Tool names use letters, numbers, _ and - and must not contain __.',
      ),
    ).toBeInTheDocument();
  });

  it('deletes a stored server after confirming', async () => {
    const server = makeServer({ name: 'docs' });
    const { fetchMock, setServers } = stubApi({
      onDelete: () => {
        setServers([]);
        return jsonResponse(null, 204);
      },
    });
    setServers([server]);
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('docs');
    await user.click(screen.getByRole('button', { name: 'Delete docs' }));

    const confirm = screen.getByRole('alertdialog');
    expect(confirm).toHaveTextContent('Delete docs?');
    await user.click(within(confirm).getByRole('button', { name: 'Delete' }));

    await waitFor(() =>
      expect(
        screen.getByText('No MCP servers yet. Add one to offer its tools.'),
      ).toBeInTheDocument(),
    );
    expect(requests(fetchMock, 'DELETE')).toEqual([
      ['/api/mcp-servers/docs', expect.objectContaining({ method: 'DELETE' })],
    ]);
  });

  it('saves an OAuth server without connecting and highlights its Connect action', async () => {
    const created = makeServer({
      name: 'oauth-docs',
      status: 'not_connected',
      auth: { kind: 'oauth', oauth_connected: false },
    });
    const { fetchMock, setServers } = stubApi({
      onCreate: () => {
        setServers([created]);
        return jsonResponse({ success: true, data: created }, 201);
      },
    });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('No MCP servers yet. Add one to offer its tools.');
    await user.click(screen.getByRole('button', { name: 'Add server' }));
    await user.type(screen.getByLabelText('Name'), 'oauth-docs');
    await user.type(screen.getByLabelText('URL'), 'https://mcp.example.com/mcp');
    await user.click(screen.getByRole('radio', { name: 'OAuth' }));
    await user.type(screen.getByPlaceholderText('Add tool by name'), 'search{Enter}');
    await user.click(screen.getByRole('button', { name: 'Save' }));

    await screen.findByText('oauth-docs');
    expect(
      requests(fetchMock, 'POST').some(([url]) => url.endsWith('/oauth/connect')),
    ).toBe(false);
    expect(serverRow('oauth-docs')).toHaveAttribute('data-highlighted', 'true');
    expect(
      screen.getByRole('button', { name: 'Connect oauth-docs' }),
    ).toBeInTheDocument();
  });

  it('connects from the row and shows the waiting state', async () => {
    const server = makeServer({
      name: 'oauth-docs',
      status: 'not_connected',
      auth: { kind: 'oauth' },
    });
    const { fetchMock } = stubApi({
      list: () => jsonResponse({ success: true, data: [server] }),
      onConnect: () =>
        jsonResponse({
          success: true,
          data: { authorization_url: 'https://auth.example.com/authorize' },
        }),
    });
    const tab = fakeTab();
    const open = vi.spyOn(window, 'open').mockReturnValue(tab as unknown as Window);
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('oauth-docs');
    await user.click(
      screen.getByRole('button', { name: 'Connect oauth-docs' }),
    );

    await waitFor(() =>
      expect(
        requests(fetchMock, 'POST').some(([url]) => url.endsWith('/oauth/connect')),
      ).toBe(true),
    );
    expect(open).toHaveBeenCalledWith('', '_blank');
    expect(tab.location.href).toBe('https://auth.example.com/authorize');
    expect(screen.getByText('Waiting for consent…')).toBeInTheDocument();
  });

  it('ignores a failed load that finishes after unmount', async () => {
    const read = deferred<Response>();
    stubApi({ list: () => read.promise });
    const onUnauthorized = vi.fn();
    const view = renderPage(onUnauthorized);
    view.unmount();

    await act(async () => {
      read.resolve(jsonResponse({ error: 'invalid API key' }, 401));
      await Promise.resolve();
    });

    expect(onUnauthorized).not.toHaveBeenCalled();
  });
});
