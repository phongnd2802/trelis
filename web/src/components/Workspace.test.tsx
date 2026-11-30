import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import {
  deferred,
  jsonResponse,
  sseFrame,
  sseResponse,
  stubFetch,
} from '../test/http';
import { CONVERSATION_GONE_NOTICE } from '../conversations';
import type { Conversation, DocumentRow, MCPServer, Principal } from '../types';
import { Workspace } from './Workspace';

const principal: Principal = {
  id: 'principal-1',
  name: 'alice',
  operator: false,
  groups: [],
};

const operator: Principal = {
  ...principal,
  id: 'operator-1',
  name: 'olga',
  operator: true,
};

function documentRow(id: string, overrides: Partial<DocumentRow> = {}): DocumentRow {
  return {
    id,
    title: `Document ${id}`,
    file_name: `${id}.md`,
    file_type: 'md',
    file_size: 10,
    parse_status: 'completed',
    owned: true,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...overrides,
  };
}

function mcpServerRow(overrides: Partial<MCPServer> = {}): MCPServer {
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
    auth: {
      kind: 'none',
      header_value_set: false,
      client_secret_set: false,
      oauth_connected: false,
    },
    ...overrides,
  };
}

function seedStoredConversation(id: string, title: string) {
  localStorage.setItem(
    `trelis.conversations.${principal.id}`,
    JSON.stringify([{ id, title, updated_at: '2026-01-01T00:00:00Z' }]),
  );
}

function conversationResponse(): Response {
  return jsonResponse({
    success: true,
    data: {
      id: 'conversation-1',
      created_at: '2026-01-01T00:00:00Z',
      turns: [
        {
          seq: 1,
          question: 'What is the rate?',
          answer: 'Ten percent.',
          created_at: '2026-01-01T00:00:00Z',
        },
      ],
    },
  });
}

interface WorkspaceFetchOptions {
  documents?: DocumentRow[];
  conversation?: Conversation;
  conversationRead?: () => Promise<Response> | Response | undefined;
  upload?: DocumentRow;
  mcpServers?: MCPServer[];
}

function stubWorkspaceFetch(options: WorkspaceFetchOptions = {}) {
  const fetchMock = stubFetch();
  const answer = sseResponse();
  const ingest = sseResponse();
  let creates = 0;

  fetchMock.mockImplementation((input: unknown, init?: RequestInit) => {
    const url = String(input);
    const method = init?.method ?? 'GET';
    if (method === 'GET' && url.startsWith('/api/documents?page=')) {
      return Promise.resolve(
        jsonResponse({
          success: true,
          data: options.documents ?? [],
          total: (options.documents ?? []).length,
        }),
      );
    }
    if (method === 'POST' && url === '/api/documents') {
      return Promise.resolve(jsonResponse({ success: true, data: options.upload }));
    }
    if (method === 'GET' && url === '/api/mcp-servers') {
      return Promise.resolve(
        jsonResponse({ success: true, data: options.mcpServers ?? [] }),
      );
    }
    if (method === 'GET' && url.endsWith('/events')) {
      return Promise.resolve(ingest.response);
    }
    if (method === 'POST' && url === '/api/conversations') {
      creates += 1;
      return Promise.resolve(
        jsonResponse(
          {
            success: true,
            data: {
              id: `conversation-${creates}`,
              created_at: '2026-01-01T00:00:00Z',
            },
          },
          201,
        ),
      );
    }
    if (method === 'GET' && url.startsWith('/api/conversations/')) {
      const id = decodeURIComponent(url.slice('/api/conversations/'.length));
      const read = options.conversationRead?.();
      if (read) return Promise.resolve(read);
      return Promise.resolve(
        jsonResponse({
          success: true,
          data:
            options.conversation?.id === id
              ? options.conversation
              : { id, created_at: '2026-01-01T00:00:00Z', turns: [] },
        }),
      );
    }
    if (url === '/api/answer') return Promise.resolve(answer.response);
    return Promise.reject(new Error(`unexpected fetch: ${method} ${url}`));
  });

  return { fetchMock, answer, ingest };
}

function renderWorkspace(
  onUnauthorized = vi.fn(),
  who: Principal = principal,
) {
  return render(
    <Workspace
      apiKey="secret"
      principal={who}
      onSignOut={vi.fn()}
      onUnauthorized={onUnauthorized}
    />,
  );
}

async function ask(
  user: ReturnType<typeof userEvent.setup>,
  question: string,
) {
  await user.type(screen.getByLabelText('Question'), question);
  await user.click(screen.getByRole('button', { name: 'Ask' }));
}

async function goBack() {
  await act(async () => {
    window.history.back();
    // jsdom traverses its history on a timer, then fires popstate.
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
}

async function goForward() {
  await act(async () => {
    window.history.forward();
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
}

function documentsNav(): HTMLElement {
  return screen.getByRole('button', { name: 'Documents' });
}

function answerCalls(fetchMock: ReturnType<typeof stubFetch>) {
  return fetchMock.mock.calls.filter(([url]) => String(url) === '/api/answer');
}

describe('Workspace', () => {
  beforeEach(() => {
    window.history.replaceState(null, '', '/');
  });

  it('shows New conversation, Documents and Recent, marking the open view', async () => {
    stubWorkspaceFetch();
    renderWorkspace();

    expect(screen.getByRole('button', { name: 'New conversation' })).toBeInTheDocument();
    expect(documentsNav()).toHaveAttribute('data-active', 'false');
    expect(screen.getByText('Recent')).toBeInTheDocument();
    expect(screen.getByText('No conversations yet')).toBeInTheDocument();
  });

  it('shows MCP Servers to an operator and opens its page', async () => {
    stubWorkspaceFetch({ mcpServers: [mcpServerRow()] });
    const user = userEvent.setup();
    renderWorkspace(vi.fn(), operator);

    const item = screen.getByRole('button', { name: 'MCP Servers' });
    expect(item).toHaveAttribute('data-active', 'false');
    await user.click(item);

    expect(window.location.pathname).toBe('/mcp-servers');
    expect(item).toHaveAttribute('data-active', 'true');
    expect(
      await screen.findByRole('heading', { name: 'MCP Servers', level: 2 }),
    ).toBeInTheDocument();
    expect(await screen.findByText('docs')).toBeInTheDocument();
  });

  it('hides MCP Servers from a non-operator and replaces its address', async () => {
    window.history.replaceState(null, '', '/mcp-servers');
    const push = vi.spyOn(window.history, 'pushState');
    const { fetchMock } = stubWorkspaceFetch();
    renderWorkspace();

    expect(
      screen.queryByRole('button', { name: 'MCP Servers' }),
    ).not.toBeInTheDocument();
    expect(
      await screen.findByRole('heading', { name: 'Ask your Documents' }),
    ).toBeInTheDocument();
    expect(window.location.pathname).toBe('/');
    expect(push).not.toHaveBeenCalled();
    expect(
      screen.queryByRole('heading', { name: 'MCP Servers', level: 2 }),
    ).not.toBeInTheDocument();
    expect(
      fetchMock.mock.calls.some(([url]) => String(url) === '/api/mcp-servers'),
    ).toBe(false);
  });

  it('opens Documents at /documents, marks it active and survives a reload', async () => {
    stubWorkspaceFetch({
      documents: [documentRow('doc-1', { title: 'Tax Guide' })],
    });
    const user = userEvent.setup();
    const view = renderWorkspace();

    await user.click(documentsNav());

    expect(window.location.pathname).toBe('/documents');
    expect(documentsNav()).toHaveAttribute('data-active', 'true');
    expect(await screen.findByText('Tax Guide')).toBeInTheDocument();

    view.unmount();
    renderWorkspace();

    expect(documentsNav()).toHaveAttribute('data-active', 'true');
    expect(await screen.findByText('Tax Guide')).toBeInTheDocument();
  });

  it('does not fetch the Documents list before the first visit', async () => {
    const { fetchMock } = stubWorkspaceFetch();
    const user = userEvent.setup();
    renderWorkspace();

    expect(
      fetchMock.mock.calls.some(([url]) => String(url).startsWith('/api/documents?page=')),
    ).toBe(false);

    await user.click(documentsNav());

    await screen.findByText('No Documents yet. Upload one to start.');
    expect(
      fetchMock.mock.calls.some(([url]) => String(url).startsWith('/api/documents?page=')),
    ).toBe(true);
  });

  it('moves between the two views with the back and forward buttons', async () => {
    stubWorkspaceFetch({
      documents: [documentRow('doc-1', { title: 'Tax Guide' })],
    });
    const user = userEvent.setup();
    renderWorkspace();

    expect(
      screen.getByRole('heading', { name: 'Ask your Documents' }),
    ).toBeInTheDocument();

    await user.click(documentsNav());
    expect(await screen.findByText('Tax Guide')).toBeInTheDocument();

    await goBack();
    expect(
      screen.getByRole('heading', { name: 'Ask your Documents' }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole('heading', { name: 'Documents', level: 2 }),
    ).not.toBeInTheDocument();

    await goForward();
    expect(
      await screen.findByRole('heading', { name: 'Documents', level: 2 }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole('heading', { name: 'Ask your Documents' }),
    ).not.toBeInTheDocument();
  });

  it('closes the Upload dialog when the Documents page is left', async () => {
    window.history.replaceState(null, '', '/documents');
    stubWorkspaceFetch();
    const user = userEvent.setup();
    renderWorkspace();

    await user.click(screen.getByRole('button', { name: 'Upload' }));
    expect(
      await screen.findByRole('dialog', { name: 'Upload a Document' }),
    ).toBeInTheDocument();

    await act(async () => {
      window.history.pushState(null, '', '/');
      window.dispatchEvent(new PopStateEvent('popstate'));
    });

    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Upload a Document' }),
      ).not.toBeInTheDocument(),
    );
    expect(
      screen.getByRole('heading', { name: 'Ask your Documents' }),
    ).toBeInTheDocument();
  });

  it('closes the delete confirm when the Documents page is left without deleting', async () => {
    window.history.replaceState(null, '', '/documents');
    const { fetchMock } = stubWorkspaceFetch({
      documents: [documentRow('doc-1', { title: 'Tax Guide' })],
    });
    const user = userEvent.setup();
    renderWorkspace();

    await user.click(
      await screen.findByRole('button', { name: 'Delete Tax Guide' }),
    );
    expect(screen.getByRole('alertdialog')).toHaveTextContent('Delete Tax Guide?');

    await act(async () => {
      window.history.pushState(null, '', '/');
      window.dispatchEvent(new PopStateEvent('popstate'));
    });

    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument(),
    );
    expect(
      fetchMock.mock.calls.some(([, init]) => init?.method === 'DELETE'),
    ).toBe(false);
  });

  it('keeps a streaming answer running while Documents is shown', async () => {
    const { fetchMock, answer } = stubWorkspaceFetch();
    const user = userEvent.setup();
    renderWorkspace();

    await ask(user, 'Streaming question?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
    await act(async () => {
      answer.send(sseFrame('token', { text: 'First' }, 2));
    });
    expect(await screen.findByText('First')).toBeInTheDocument();

    await user.click(documentsNav());
    expect(
      screen.queryByRole('heading', { name: 'Streaming question?' }),
    ).not.toBeInTheDocument();

    await act(async () => {
      answer.send(sseFrame('token', { text: ' and last.' }, 3));
      answer.send(
        sseFrame('done', { answer: 'First and last.', finish_reason: 'stop' }, 4),
      );
    });

    await goBack();

    expect(await screen.findByText('First and last.')).toBeInTheDocument();
    expect(
      screen.getByRole('heading', { name: 'Streaming question?' }),
    ).toBeInTheDocument();
  });

  it('announces a finished answer while Documents is shown', async () => {
    const { fetchMock, answer } = stubWorkspaceFetch();
    const user = userEvent.setup();
    renderWorkspace();

    await ask(user, 'Streaming question?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
    await user.click(documentsNav());

    await act(async () => {
      answer.send(sseFrame('done', { answer: 'Done.', finish_reason: 'stop' }, 2));
    });

    await waitFor(() =>
      expect(
        document.querySelector('[data-slot="answer-status"]'),
      ).toHaveTextContent('Answer ready'),
    );
    expect(
      document.querySelector('[data-slot="answer-status"]')?.closest('[hidden]'),
    ).toBeNull();
  });

  it('announces a Conversation dropped while Documents is shown', async () => {
    const { fetchMock, answer } = stubWorkspaceFetch({
      conversationRead: () =>
        jsonResponse(
          {
            success: false,
            error: { code: 1004, message: 'conversation not found' },
          },
          404,
        ),
    });
    const user = userEvent.setup();
    renderWorkspace();

    await ask(user, 'Streaming question?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
    await user.click(documentsNav());

    await act(async () => {
      answer.send(sseFrame('done', { answer: 'Done.', finish_reason: 'stop' }, 2));
    });

    await waitFor(() =>
      expect(
        document.querySelector('[data-slot="answer-status"]'),
      ).toHaveTextContent(CONVERSATION_GONE_NOTICE),
    );
    expect(
      document.querySelector('[data-slot="answer-status"]')?.closest('[hidden]'),
    ).toBeNull();
  });

  it('keeps an ingest follower running while the Ask view is shown', async () => {
    window.history.replaceState(null, '', '/documents');
    const { ingest } = stubWorkspaceFetch({
      upload: documentRow('doc-new', {
        title: 'New Note',
        parse_status: 'pending',
      }),
    });
    const user = userEvent.setup();
    renderWorkspace();

    await screen.findByText('No Documents yet. Upload one to start.');
    await user.click(screen.getByRole('button', { name: 'Upload' }));
    await user.upload(
      screen.getByLabelText('Source File'),
      new File(['hello'], 'note.md', { type: 'text/markdown' }),
    );
    await user.click(screen.getByRole('button', { name: 'Upload' }));
    await waitFor(() =>
      expect(
        document.querySelector('[data-document-id="doc-new"]'),
      ).toBeInTheDocument(),
    );
    await user.click(screen.getByRole('button', { name: 'Done' }));

    await goBack();
    expect(
      screen.getByRole('heading', { name: 'Ask your Documents' }),
    ).toBeInTheDocument();

    await act(async () => {
      ingest.send(
        sseFrame(
          'completed',
          {
            document_id: 'doc-new',
            upload_id: 'upload-1',
            type: 'completed',
            detail: {},
            created_at: '2026-01-01T00:00:00Z',
          },
          1,
        ),
      );
    });

    await user.click(documentsNav());

    const row = await screen.findByText('New Note');
    expect(row.closest('[data-document-id]')).toHaveTextContent('Completed');
  });

  it('navigates to the Ask view and opens a Conversation picked from Recent', async () => {
    window.history.replaceState(null, '', '/documents');
    seedStoredConversation('conversation-1', 'What is the rate?');
    stubWorkspaceFetch({
      documents: [],
      conversation: {
        id: 'conversation-1',
        created_at: '2026-01-01T00:00:00Z',
        turns: [
          {
            seq: 1,
            question: 'What is the rate?',
            answer: 'Ten percent.',
            created_at: '2026-01-01T00:00:00Z',
          },
        ],
      },
    });
    const user = userEvent.setup();
    renderWorkspace();

    await user.click(
      await screen.findByRole('button', { name: 'What is the rate?' }),
    );

    expect(window.location.pathname).toBe('/');
    expect(await screen.findByText('Ten percent.')).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: 'What is the rate?' }),
    ).toHaveAttribute('data-active', 'true');
    expect(documentsNav()).toHaveAttribute('data-active', 'false');
  });

  it('ignores a Recent pick that finishes after a Documents click', async () => {
    window.history.replaceState(null, '', '/documents');
    seedStoredConversation('conversation-1', 'What is the rate?');
    const read = deferred<Response>();
    stubWorkspaceFetch({ conversationRead: () => read.promise });
    const user = userEvent.setup();
    renderWorkspace();

    await user.click(
      await screen.findByRole('button', { name: 'What is the rate?' }),
    );
    await user.click(documentsNav());

    await act(async () => {
      read.resolve(conversationResponse());
    });

    expect(window.location.pathname).toBe('/documents');
    expect(
      screen.queryByRole('heading', { name: 'What is the rate?', hidden: true }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole('heading', { name: 'Documents', level: 2 }),
    ).toBeInTheDocument();
  });

  it('ignores a failed Recent pick that a Documents click overtook', async () => {
    window.history.replaceState(null, '', '/documents');
    seedStoredConversation('conversation-1', 'What is the rate?');
    const read = deferred<Response>();
    stubWorkspaceFetch({ conversationRead: () => read.promise });
    const onUnauthorized = vi.fn();
    const user = userEvent.setup();
    renderWorkspace(onUnauthorized);

    await user.click(
      await screen.findByRole('button', { name: 'What is the rate?' }),
    );
    await user.click(documentsNav());

    await act(async () => {
      read.resolve(jsonResponse({ error: 'invalid API key' }, 401));
    });

    expect(onUnauthorized).not.toHaveBeenCalled();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(window.location.pathname).toBe('/documents');
  });

  it('ignores a Recent pick that finishes after Back', async () => {
    window.history.pushState(null, '', '/documents');
    seedStoredConversation('conversation-1', 'What is the rate?');
    const read = deferred<Response>();
    stubWorkspaceFetch({ conversationRead: () => read.promise });
    const user = userEvent.setup();
    renderWorkspace();

    await user.click(
      await screen.findByRole('button', { name: 'What is the rate?' }),
    );
    await goBack();
    expect(
      screen.getByRole('heading', { name: 'Ask your Documents' }),
    ).toBeInTheDocument();

    await act(async () => {
      read.resolve(conversationResponse());
    });

    expect(window.location.pathname).toBe('/');
    expect(
      screen.queryByRole('heading', { name: 'What is the rate?', hidden: true }),
    ).not.toBeInTheDocument();
  });

  it('marks the open Conversation only while the Ask view is shown', async () => {
    seedStoredConversation('conversation-1', 'What is the rate?');
    stubWorkspaceFetch({
      conversation: {
        id: 'conversation-1',
        created_at: '2026-01-01T00:00:00Z',
        turns: [],
      },
    });
    const user = userEvent.setup();
    renderWorkspace();

    const entry = await screen.findByRole('button', { name: 'What is the rate?' });
    await user.click(entry);
    expect(entry).toHaveAttribute('data-active', 'true');

    await user.click(documentsNav());
    expect(entry).toHaveAttribute('data-active', 'false');

    await goBack();
    expect(entry).toHaveAttribute('data-active', 'true');
  });

  it('starts an empty Ask view from New conversation on the Documents page', async () => {
    stubWorkspaceFetch();
    const user = userEvent.setup();
    renderWorkspace();

    await ask(user, 'First question?');
    await waitFor(() => expect(window.location.pathname).toBe('/'));
    await user.click(documentsNav());
    expect(window.location.pathname).toBe('/documents');

    await user.click(screen.getByRole('button', { name: 'New conversation' }));

    expect(window.location.pathname).toBe('/');
    expect(
      await screen.findByRole('heading', { name: 'Ask your Documents' }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole('heading', { name: 'First question?' }),
    ).not.toBeInTheDocument();
  });
});
