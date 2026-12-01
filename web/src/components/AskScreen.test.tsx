import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { toast } from 'sonner';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ComponentProps } from 'react';

import { EXAMPLE_QUESTIONS } from '../exampleQuestions';
import {
  blobResponse,
  deferred,
  jsonResponse,
  sseFrame,
  sseResponse,
  stubFetch,
} from '../test/http';
import { stubMobileViewport } from '../test/ui';
import { Workspace } from './Workspace';

const chunkText = 'The chunk text.\nSecond line.';
const chunkSource = '# Tax Guide\n\nIntro. The chunk text.\nSecond line. Outro.';

/** offsetsIn returns content's rune range in text. */
function offsetsIn(text: string, content: string) {
  const start = Array.from(text.slice(0, text.indexOf(content))).length;
  return {
    start_offset: start,
    end_offset: start + Array.from(content).length,
  };
}

const chunk = {
  id: 'chunk-1',
  document_id: 'doc-1',
  seq: 3,
  content: chunkText,
  context_header: 'Section A',
  ...offsetsIn(chunkSource, chunkText),
  created_at: '2026-01-01T00:00:00Z',
};

const documentInfo = {
  id: 'doc-1',
  title: 'Tax Guide',
  file_name: 'tax.md',
  file_type: 'md',
  file_size: 10,
  file_hash: 'hash',
  parse_status: 'completed',
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
};

const secondChunkText = 'The second chunk text.';
const secondChunkSource = '# Audit Notes\n\nIntro. The second chunk text. Outro.';

const secondChunk = {
  ...chunk,
  id: 'chunk-2',
  document_id: 'doc-2',
  seq: 4,
  content: secondChunkText,
  context_header: '',
  ...offsetsIn(secondChunkSource, secondChunkText),
};

const secondDocumentInfo = {
  ...documentInfo,
  id: 'doc-2',
  title: 'Audit Notes',
  file_name: 'audit.md',
};

const principal = { id: 'principal-1', name: 'alice', operator: false, groups: [] };

/** sourceFileResponse answers a Document's Source File with Markdown text. */
function sourceFileResponse(text: string): Response {
  return blobResponse(new Blob([text], { type: 'text/markdown' }));
}

function answerCalls(fetchMock: ReturnType<typeof stubFetch>) {
  return fetchMock.mock.calls.filter(([url]) => String(url) === '/api/answer');
}

/**
 * Stubs fetch with an empty Documents page and an empty Conversation, then
 * handler for anything a test needs to answer itself.
 */
function stubApiFetch(
  handler?: (url: string, init?: RequestInit) => Promise<Response> | undefined,
) {
  const fetchMock = stubFetch();
  let conversations = 0;
  fetchMock.mockImplementation((input: unknown, init?: RequestInit) => {
    const url = String(input);
    if (url.startsWith('/api/documents?page=')) {
      return Promise.resolve(jsonResponse({ success: true, data: [], total: 0 }));
    }
    const handled = handler?.(url, init);
    if (handled) return handled;
    if (url === '/api/conversations' && init?.method === 'POST') {
      conversations += 1;
      return Promise.resolve(
        jsonResponse(
          {
            success: true,
            data: {
              id: `conversation-${conversations}`,
              created_at: '2026-01-01T00:00:00Z',
            },
          },
          201,
        ),
      );
    }
    if (url.startsWith('/api/conversations/')) {
      const id = decodeURIComponent(url.slice('/api/conversations/'.length));
      return Promise.resolve(
        jsonResponse({
          success: true,
          data: { id, created_at: '2026-01-01T00:00:00Z', turns: [] },
        }),
      );
    }
    return Promise.reject(new Error(`unexpected fetch: ${url}`));
  });
  return fetchMock;
}

function conversationPosts(fetchMock: ReturnType<typeof stubFetch>) {
  return fetchMock.mock.calls.filter(
    ([url, init]) =>
      String(url) === '/api/conversations' && (init as RequestInit | undefined)?.method === 'POST',
  );
}

function conversationReads(fetchMock: ReturnType<typeof stubFetch>) {
  return fetchMock.mock.calls.filter(([url, init]) => {
    const method = (init as RequestInit | undefined)?.method ?? 'GET';
    return method === 'GET' && String(url).startsWith('/api/conversations/');
  });
}

function seedStoredConversations(
  conversations: Array<{ id: string; title: string }>,
  principalId = 'principal-1',
) {
  localStorage.setItem(
    `trelis.conversations.${principalId}`,
    JSON.stringify(
      conversations.map((conversation) => ({
        ...conversation,
        updated_at: '2026-01-01T00:00:00Z',
      })),
    ),
  );
}

function seedStoredConversation(
  id: string,
  title: string,
  principalId = 'principal-1',
) {
  seedStoredConversations([{ id, title }], principalId);
}

const CONVERSATION_GONE_NOTICE =
  'That conversation is no longer available. Ask again to start a new one.';

function storedConversationList(principalId = 'principal-1') {
  return JSON.parse(
    localStorage.getItem(`trelis.conversations.${principalId}`) ?? '[]',
  );
}

function renderAsk(overrides: Partial<ComponentProps<typeof Workspace>> = {}) {
  return render(
    <Workspace
      apiKey="secret"
      principal={principal}
      onSignOut={vi.fn()}
      onUnauthorized={vi.fn()}
      {...overrides}
    />,
  );
}

async function ask(user: ReturnType<typeof userEvent.setup>, question = 'What is the rate?') {
  await user.type(screen.getByLabelText('Question'), question);
  await user.click(screen.getByRole('button', { name: 'Ask' }));
}

function toolCallFrame(
  step = 1,
  callId = 'call-1',
  tool = 'chunk_search',
  args: unknown = { query: 'rate' },
  id = 2,
) {
  return sseFrame(
    'tool_call',
    { step, call_id: callId, tool, arguments: args },
    id,
  );
}

function toolResultFrame(
  sources: unknown[],
  error?: string,
  id = 3,
) {
  return sseFrame(
    'tool_result',
    {
      step: 1,
      call_id: 'call-1',
      tool: 'chunk_search',
      sources,
      ...(error === undefined ? {} : { error }),
    },
    id,
  );
}

function progressFrame(
  step: string,
  status: 'started' | 'finished' | 'failed',
  detail?: Record<string, unknown>,
  id = 2,
) {
  return sseFrame(
    'progress',
    { step, status, ...(detail === undefined ? {} : { detail }) },
    id,
  );
}

function approvalPayload(overrides: Record<string, unknown> = {}) {
  return {
    id: 'approval-1',
    answer_id: 'answer-1',
    conversation_id: 'conversation-1',
    call_id: 'call-1',
    tool: 'docs__search',
    arguments: { query: 'rate' },
    status: 'pending',
    remember: false,
    created_at: '2026-01-01T00:00:00Z',
    expires_at: new Date(Date.now() + 120_000).toISOString(),
    resolved_at: null,
    ...overrides,
  };
}

/**
 * Streams one Agent Answer step that waits for a Tool Approval, after asking
 * the question with Enter so the textarea keeps focus.
 */
async function renderPendingApproval(
  approvalResponse: (init: RequestInit) => Response | Promise<Response> = () =>
    jsonResponse({ success: true, data: approvalPayload({ status: 'approved' }) }),
  expiresAt = new Date(Date.now() + 120_000).toISOString(),
) {
  const stream = sseResponse();
  const fetchMock = stubApiFetch((url, init) => {
    if (url === '/api/answer') return Promise.resolve(stream.response);
    if (url === '/api/tool-approvals/approval-1') {
      return Promise.resolve(approvalResponse(init ?? {}));
    }
    return undefined;
  });
  const user = userEvent.setup();
  renderAsk();

  await user.click(screen.getByRole('radio', { name: 'Agent' }));
  await user.type(screen.getByLabelText('Question'), 'What is the rate?{Enter}');
  await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

  const approval = approvalPayload({ expires_at: expiresAt });
  await act(async () => {
    stream.send(toolCallFrame(1, 'call-1', 'docs__search', { query: 'rate' }));
    stream.send(
      sseFrame(
        'tool_approval',
        {
          approval_id: approval.id,
          step: 1,
          call_id: approval.call_id,
          tool: approval.tool,
          arguments: approval.arguments,
          expires_at: approval.expires_at,
        },
        3,
      ),
    );
  });
  await screen.findByText('Tool approval needed');

  return { user, stream, fetchMock, approval };
}

function approvalCall(fetchMock: ReturnType<typeof stubFetch>) {
  return fetchMock.mock.calls.find(
    ([url]) => String(url) === '/api/tool-approvals/approval-1',
  );
}

async function flushPromises() {
  for (let turn = 0; turn < 20; turn += 1) await Promise.resolve();
}

/**
 * Opens a pending Tool Approval with the fake clock the test installed,
 * without userEvent, whose clicks need timers the fake clock holds.
 */
async function renderPendingApprovalOnFakeClock(expiresAt: string) {
  const stream = sseResponse();
  const fetchMock = stubApiFetch((url) =>
    url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
  );
  renderAsk();

  fireEvent.click(screen.getByRole('radio', { name: 'Agent' }));
  fireEvent.change(screen.getByLabelText('Question'), {
    target: { value: 'What is the rate?' },
  });
  fireEvent.click(screen.getByRole('button', { name: 'Ask' }));
  await act(async () => {
    await flushPromises();
  });
  expect(answerCalls(fetchMock)).toHaveLength(1);

  await act(async () => {
    stream.send(toolCallFrame(1, 'call-1', 'docs__search'));
    stream.send(
      sseFrame(
        'tool_approval',
        {
          approval_id: 'approval-1',
          step: 1,
          call_id: 'call-1',
          tool: 'docs__search',
          arguments: { query: 'rate' },
          expires_at: expiresAt,
        },
        3,
      ),
    );
    await flushPromises();
  });

  return { stream, fetchMock };
}

function stubTwoSourceAnswer() {
  const stream = sseResponse();
  const fetchMock = stubApiFetch((url) => {
    if (url === '/api/answer') return Promise.resolve(stream.response);
    if (url === '/api/chunks/chunk-1') {
      return Promise.resolve(jsonResponse({ success: true, data: chunk }));
    }
    if (url === '/api/documents/doc-1') {
      return Promise.resolve(jsonResponse({ success: true, data: documentInfo }));
    }
    if (url === '/api/documents/doc-1/file') {
      return Promise.resolve(sourceFileResponse(chunkSource));
    }
    if (url === '/api/chunks/chunk-2') {
      return Promise.resolve(jsonResponse({ success: true, data: secondChunk }));
    }
    if (url === '/api/documents/doc-2') {
      return Promise.resolve(jsonResponse({ success: true, data: secondDocumentInfo }));
    }
    if (url === '/api/documents/doc-2/file') {
      return Promise.resolve(sourceFileResponse(secondChunkSource));
    }
    return undefined;
  });
  return { fetchMock, stream };
}

async function renderAnsweredSources() {
  const { fetchMock, stream } = stubTwoSourceAnswer();
  const user = userEvent.setup();
  renderAsk();

  await ask(user, 'What changed?');
  await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

  await act(async () => {
    stream.send(sseFrame('token', { text: 'See [1, 2].' }, 2));
    stream.send(
      sseFrame('citation', { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' }, 3),
    );
    stream.send(
      sseFrame('citation', { marker: 2, chunk_id: 'chunk-2', document_id: 'doc-2' }, 4),
    );
    stream.send(sseFrame('done', { answer: 'See [1, 2].', finish_reason: 'stop' }, 5));
  });

  return user;
}

function stubOneSourceAnswer() {
  const stream = sseResponse();
  const fetchMock = stubApiFetch((url) => {
    if (url === '/api/answer') return Promise.resolve(stream.response);
    if (url === '/api/chunks/chunk-1') {
      return Promise.resolve(jsonResponse({ success: true, data: chunk }));
    }
    if (url === '/api/documents/doc-1') {
      return Promise.resolve(jsonResponse({ success: true, data: documentInfo }));
    }
    if (url === '/api/documents/doc-1/file') {
      return Promise.resolve(sourceFileResponse(chunkSource));
    }
    return undefined;
  });
  return { fetchMock, stream };
}

async function renderOneSourceAnswer() {
  const { fetchMock, stream } = stubOneSourceAnswer();
  const user = userEvent.setup();
  renderAsk();

  await ask(user, 'What changed?');
  await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

  await act(async () => {
    stream.send(sseFrame('token', { text: 'See [1].' }, 2));
    stream.send(
      sseFrame('citation', { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' }, 3),
    );
    stream.send(sseFrame('done', { answer: 'See [1].', finish_reason: 'stop' }, 4));
  });

  return user;
}

async function renderFailedAnswer(message = 'generation failed') {
  const stream = sseResponse();
  const fetchMock = stubApiFetch((url) =>
    url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
  );
  const user = userEvent.setup();
  const view = renderAsk();

  await ask(user);
  await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
  await act(async () => {
    stream.send(sseFrame('error', { message }, 2));
  });
  await screen.findByText(`This answer failed: ${message}`);
  return { ...view, user, stream, fetchMock };
}

function stubClipboard(writeText: (text: string) => Promise<void>) {
  Object.defineProperty(navigator, 'clipboard', {
    configurable: true,
    value: { writeText },
  });
}

function toastMessages(): string[] {
  return Array.from(document.querySelectorAll('[data-sonner-toast]')).map(
    (toastNode) => toastNode.textContent ?? '',
  );
}

function toastRetry(): HTMLElement {
  const toastNode = document.querySelector<HTMLElement>('[data-sonner-toast]');
  if (!toastNode) throw new Error('no toast is showing');
  return within(toastNode).getByRole('button', { name: 'Retry' });
}

function answerStatus(): HTMLElement {
  const region = document.querySelector<HTMLElement>('[data-slot="answer-status"]');
  if (!region) throw new Error('the answer status region is missing');
  return region;
}

function copyStatus(): HTMLElement {
  const region = document.querySelector<HTMLElement>('[data-slot="copy-status"]');
  if (!region) throw new Error('the copy status region is missing');
  return region;
}

afterEach(() => {
  Reflect.deleteProperty(navigator, 'clipboard');
});

function sourceCards(): HTMLElement[] {
  return Array.from(document.querySelectorAll<HTMLElement>('[data-slot="source-card"]'));
}

describe('AskScreen', () => {
  it('submits with Enter', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await user.type(screen.getByLabelText('Question'), 'What is the rate?{Enter}');

    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
    const [, init] = answerCalls(fetchMock)[0] as [string, RequestInit];
    expect(JSON.parse(String(init.body))).toEqual({
      query: 'What is the rate?',
      debug: false,
      conversation_id: 'conversation-1',
      retrieval_config: { techniques: ['dense', 'query_rewrite'] },
    });

    await act(async () => {
      stream.close();
    });
  });

  it('does not submit with Enter while the question is blank', async () => {
    const fetchMock = stubApiFetch();
    const user = userEvent.setup();
    renderAsk();
    const textarea = screen.getByLabelText('Question');

    await user.click(textarea);
    await user.keyboard('{Enter}');

    expect(answerCalls(fetchMock)).toHaveLength(0);
  });

  it('inserts a newline with Shift+Enter without submitting', async () => {
    const fetchMock = stubApiFetch();
    const user = userEvent.setup();
    renderAsk();
    const textarea = screen.getByLabelText('Question');

    await user.type(textarea, 'First line{Shift>}{Enter}{/Shift}Second line');

    expect(textarea).toHaveValue('First line\nSecond line');
    expect(answerCalls(fetchMock)).toHaveLength(0);
  });

  it('does not submit Enter during IME composition', async () => {
    const fetchMock = stubApiFetch();
    const user = userEvent.setup();
    renderAsk();
    const textarea = screen.getByLabelText('Question');

    await user.type(textarea, 'Câu hỏi');
    fireEvent.keyDown(textarea, { key: 'Enter', isComposing: true, keyCode: 229 });

    expect(answerCalls(fetchMock)).toHaveLength(0);
    expect(textarea).toHaveValue('Câu hỏi');
  });

  it('stops the answer from the input icon button', async () => {
    stubApiFetch((url, init) => {
      if (url !== '/api/answer') return undefined;
      return new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener('abort', () => {
          reject(new DOMException('Aborted', 'AbortError'));
        });
      });
    });
    const user = userEvent.setup();
    renderAsk();

    await user.type(screen.getByLabelText('Question'), 'What is the rate?');
    await user.click(screen.getByRole('button', { name: 'Ask' }));
    await user.click(await screen.findByRole('button', { name: 'Stop' }));

    expect(await screen.findByText('Stopped.')).toBeInTheDocument();
    expect(answerStatus()).toHaveTextContent('Stopped');
    expect(screen.getByRole('button', { name: 'Ask' })).toBeInTheDocument();
    expect(toastMessages()).toEqual([]);
  });

  it('stops a turn while its Conversation is still being created', async () => {
    const created = deferred<Response>();
    const fetchMock = stubApiFetch((url, init) => {
      if (url === '/api/conversations' && init?.method === 'POST') {
        return created.promise;
      }
      return undefined;
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(conversationPosts(fetchMock)).toHaveLength(1));
    await user.click(screen.getByRole('button', { name: 'Stop' }));

    await act(async () => {
      created.resolve(
        jsonResponse(
          {
            success: true,
            data: { id: 'conversation-1', created_at: '2026-01-01T00:00:00Z' },
          },
          201,
        ),
      );
    });

    expect(await screen.findByText('Stopped.')).toBeInTheDocument();
    expect(toastMessages()).toEqual([]);
    expect(answerCalls(fetchMock)).toHaveLength(0);
  });

  it('shows no toast when a stopped Conversation creation fails', async () => {
    const created = deferred<Response>();
    const fetchMock = stubApiFetch((url, init) => {
      if (url === '/api/conversations' && init?.method === 'POST') {
        return created.promise;
      }
      return undefined;
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(conversationPosts(fetchMock)).toHaveLength(1));
    await user.click(screen.getByRole('button', { name: 'Stop' }));

    await act(async () => {
      created.resolve(
        jsonResponse(
          {
            success: false,
            error: { code: 1006, message: 'Conversation creation failed.' },
          },
          500,
        ),
      );
    });

    expect(await screen.findByText('Stopped.')).toBeInTheDocument();
    expect(toastMessages()).toEqual([]);
    expect(screen.queryByText(/This answer failed/)).not.toBeInTheDocument();
  });

  it('shows no toast when an error arrives after Stop', async () => {
    const stream = sseResponse();
    stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    expect(
      await screen.findByRole('button', { name: 'Stop' }),
    ).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Stop' }));
    expect(await screen.findByText('Stopped.')).toBeInTheDocument();

    await act(async () => {
      stream.send(sseFrame('error', { message: 'after stop' }, 2));
      stream.close();
    });

    await waitFor(() => expect(toastMessages()).toEqual([]));
    expect(
      screen.queryByText('This answer failed: after stop'),
    ).not.toBeInTheDocument();
    expect(answerStatus()).toHaveTextContent('Stopped');
  });

  it('shows a token while the stream is still open', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(sseFrame('started', { answer_id: 'answer-1' }));
      stream.send(sseFrame('token', { text: 'Hello' }, 2));
    });

    expect(await screen.findByText('Hello')).toBeInTheDocument();

    await act(async () => {
      stream.close();
    });
  });

  it('shows a citation chip as soon as its citation streams in', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(sseFrame('token', { text: 'See [1].' }, 2));
    });

    expect(screen.queryByRole('button', { name: 'Source 1' })).not.toBeInTheDocument();

    await act(async () => {
      stream.send(
        sseFrame('citation', { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' }, 3),
      );
    });

    expect(await screen.findByRole('button', { name: 'Source 1' })).toBeInTheDocument();

    await act(async () => {
      stream.close();
    });
  });

  it('keeps a focused citation chip while tokens stream', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(sseFrame('token', { text: 'See [1].' }, 2));
      stream.send(
        sseFrame('citation', { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' }, 3),
      );
    });

    const chip = await screen.findByRole('button', { name: 'Source 1' });
    chip.focus();
    expect(chip).toHaveFocus();

    await act(async () => {
      stream.send(sseFrame('token', { text: ' More text.' }, 4));
    });

    expect(screen.getByRole('button', { name: 'Source 1' })).toBe(chip);
    expect(chip).toHaveFocus();

    await act(async () => {
      stream.close();
    });
  });

  it('replaces the streamed text with the cleaned answer on done', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(sseFrame('token', { text: 'Streamed answer [1].' }, 2));
      stream.send(
        sseFrame(
          'citation',
          { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' },
          3,
        ),
      );
      stream.send(sseFrame('done', { answer: 'Cleaned answer [1].', finish_reason: 'stop' }, 4));
    });

    expect(await screen.findByText(/Cleaned answer/)).toBeInTheDocument();
    expect(screen.queryByText(/Streamed answer/)).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Source 1' })).toBeInTheDocument();
  });

  it('renders each cited number in a list as its own source button', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(sseFrame('token', { text: 'See [1, 3].' }, 2));
      stream.send(
        sseFrame(
          'citation',
          { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' },
          3,
        ),
      );
      stream.send(
        sseFrame(
          'citation',
          { marker: 3, chunk_id: 'chunk-3', document_id: 'doc-3' },
          4,
        ),
      );
      stream.send(sseFrame('done', { answer: 'See [1, 3].', finish_reason: 'stop' }, 5));
    });

    expect(await screen.findByRole('button', { name: 'Source 1' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Source 3' })).toBeInTheDocument();
    expect(screen.getByText(/See \[/)).toBeInTheDocument();
  });

  it('shows a provider rejection that arrives as an error event', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(
        sseFrame('error', { message: 'model provider rejected the call' }, 2),
      );
    });

    expect(
      await screen.findByText(
        'This answer failed: model provider rejected the call',
      ),
    ).toHaveAttribute('role', 'alert');
    expect(answerStatus()).toHaveTextContent('Answer failed');
    await waitFor(() =>
      expect(toastMessages().join(' ')).toContain(
        'model provider rejected the call',
      ),
    );
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/answer',
      expect.objectContaining({
        method: 'POST',
        headers: expect.objectContaining({
          Authorization: 'Bearer secret',
          Accept: 'text/event-stream',
          'Content-Type': 'application/json',
        }),
      }),
    );
    const [, init] = answerCalls(fetchMock)[0] as [string, RequestInit];
    expect(JSON.parse(String(init.body))).toEqual({
      query: 'What is the rate?',
      debug: false,
      conversation_id: 'conversation-1',
      retrieval_config: { techniques: ['dense', 'query_rewrite'] },
    });
  });

  it('shows an error frame and keeps the text streamed so far', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(sseFrame('token', { text: 'Partial answer' }, 2));
      stream.send(sseFrame('error', { message: 'generation failed' }, 3));
    });

    expect(await screen.findByText('Partial answer')).toBeInTheDocument();
    expect(
      await screen.findByText('This answer failed: generation failed'),
    ).toHaveAttribute('role', 'alert');
    expect(answerStatus()).toHaveTextContent('Answer failed');
    await waitFor(() =>
      expect(toastMessages().join(' ')).toContain('generation failed'),
    );
  });

  it('opens the cited Chunk and its Document when a source is clicked', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) => {
      if (url === '/api/answer') return Promise.resolve(stream.response);
      if (url === '/api/chunks/chunk-1') {
        return Promise.resolve(jsonResponse({ success: true, data: chunk }));
      }
      if (url === '/api/documents/doc-1') {
        return Promise.resolve(jsonResponse({ success: true, data: documentInfo }));
      }
      if (url === '/api/documents/doc-1/file') {
        return Promise.resolve(sourceFileResponse(chunkSource));
      }
      return undefined;
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(sseFrame('token', { text: 'See [1].' }, 2));
      stream.send(
        sseFrame(
          'citation',
          { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' },
          3,
        ),
      );
      stream.send(sseFrame('done', { answer: 'See [1].', finish_reason: 'stop' }, 4));
    });

    const source = await screen.findByRole('button', { name: 'Source 1' });
    await user.click(source);

    const dialog = await screen.findByRole('dialog', { name: 'Source 1' });
    expect(within(dialog).getByText('Tax Guide (tax.md)')).toBeInTheDocument();
    await waitFor(() =>
      expect(
        document.querySelector('[data-chunk-highlight]')?.textContent,
      ).toContain('The chunk text.'),
    );
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/chunks/chunk-1',
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer secret' }),
      }),
    );
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/documents/doc-1/file',
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer secret' }),
      }),
    );
  });

  it('says a missing source is not available', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) => {
      if (url === '/api/answer') return Promise.resolve(stream.response);
      if (url === '/api/chunks/chunk-1' || url === '/api/documents/doc-1') {
        return Promise.resolve(
          jsonResponse(
            { success: false, error: { code: 1004, message: 'chunk not found' } },
            404,
          ),
        );
      }
      return undefined;
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(sseFrame('token', { text: 'See [1].' }, 2));
      stream.send(
        sseFrame(
          'citation',
          { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' },
          3,
        ),
      );
      stream.send(sseFrame('done', { answer: 'See [1].', finish_reason: 'stop' }, 4));
    });

    await user.click(await screen.findByRole('button', { name: 'Source 1' }));

    const dialog = await screen.findByRole('dialog', { name: 'Source 1' });
    expect(await within(dialog).findByText('Source not available.')).toBeInTheDocument();
  });

  it('reports a 401 from the answer to the app', async () => {
    stubApiFetch((url) =>
      url === '/api/answer'
        ? Promise.resolve(jsonResponse({ error: 'invalid API key' }, 401))
        : undefined,
    );
    const onUnauthorized = vi.fn();
    const user = userEvent.setup();
    render(
      <Workspace
        apiKey="secret"
        principal={principal}
        onSignOut={vi.fn()}
        onUnauthorized={onUnauthorized}
      />,
    );

    await ask(user);

    await waitFor(() => expect(onUnauthorized).toHaveBeenCalledTimes(1));
    expect(toastMessages()).toEqual([]);
  });

  it('signs out from the header', async () => {
    stubApiFetch();
    const onSignOut = vi.fn();
    const user = userEvent.setup();
    render(
      <Workspace
        apiKey="secret"
        principal={principal}
        onSignOut={onSignOut}
        onUnauthorized={vi.fn()}
      />,
    );

    await user.click(screen.getByRole('button', { name: 'Sign out' }));

    expect(onSignOut).toHaveBeenCalledTimes(1);
  });

  it('overrides the theme from the sidebar menu', async () => {
    stubApiFetch();
    const user = userEvent.setup();
    renderAsk();

    await user.click(screen.getByRole('button', { name: 'Theme' }));
    await user.click(await screen.findByRole('menuitemradio', { name: 'Dark' }));

    expect(document.documentElement).toHaveClass('dark');
    expect(localStorage.getItem('trelis.theme')).toBe('dark');
  });

  it('switches to another citation and makes room for the sheet on desktop', async () => {
    const user = await renderAnsweredSources();
    const inset = document.querySelector('[data-slot="sidebar-inset"]');
    expect(inset).not.toHaveClass('pr-(--source-panel-width)');

    const sourceButton = await screen.findByRole('button', { name: 'Source 1' });
    await user.click(sourceButton);

    const first = await screen.findByRole('dialog', { name: 'Source 1' });
    expect(first).toBeInTheDocument();
    expect(sourceButton).toHaveFocus();
    expect(document.querySelector('[data-slot="sheet-overlay"]')).toBeNull();
    expect(inset).toHaveClass('pr-(--source-panel-width)');
    await waitFor(() =>
      expect(
        document.querySelector('[data-chunk-highlight]')?.textContent,
      ).toContain('The chunk text.'),
    );

    await user.click(screen.getByRole('button', { name: 'Source 2' }));

    expect(await screen.findByRole('dialog', { name: 'Source 2' })).toBeInTheDocument();
    await waitFor(() =>
      expect(
        document.querySelector('[data-chunk-highlight]')?.textContent,
      ).toBe('The second chunk text.'),
    );

    const sourceTwo = screen.getByRole('button', { name: 'Source 2' });
    await user.click(screen.getByRole('button', { name: 'Close' }));

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    await waitFor(() => expect(sourceTwo).toHaveFocus());
    expect(inset).not.toHaveClass('pr-(--source-panel-width)');
    expect(screen.getByRole('button', { name: 'Source 1' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Source 2' })).toBeInTheDocument();
  });

  it('moves between the same Document’s cited Chunks with Prev and Next', async () => {
    const stream = sseResponse();
    const text = [
      '# Tax Guide',
      '',
      'Intro. First cited passage. Between. Second cited passage. End.',
    ].join('\n');
    const firstChunk = {
      ...chunk,
      content: 'First cited passage.',
      ...offsetsIn(text, 'First cited passage.'),
    };
    const secondChunkOfSameDocument = {
      ...chunk,
      id: 'chunk-1b',
      seq: 4,
      content: 'Second cited passage.',
      ...offsetsIn(text, 'Second cited passage.'),
    };
    const fetchMock = stubApiFetch((url) => {
      if (url === '/api/answer') return Promise.resolve(stream.response);
      if (url === '/api/chunks/chunk-1') {
        return Promise.resolve(jsonResponse({ success: true, data: firstChunk }));
      }
      if (url === '/api/chunks/chunk-1b') {
        return Promise.resolve(
          jsonResponse({ success: true, data: secondChunkOfSameDocument }),
        );
      }
      if (url === '/api/documents/doc-1') {
        return Promise.resolve(jsonResponse({ success: true, data: documentInfo }));
      }
      if (url === '/api/documents/doc-1/file') {
        return Promise.resolve(sourceFileResponse(text));
      }
      return undefined;
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user, 'What changed?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(sseFrame('token', { text: 'See [1, 2].' }, 2));
      stream.send(
        sseFrame('citation', { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' }, 3),
      );
      stream.send(
        sseFrame('citation', { marker: 2, chunk_id: 'chunk-1b', document_id: 'doc-1' }, 4),
      );
      stream.send(sseFrame('done', { answer: 'See [1, 2].', finish_reason: 'stop' }, 5));
    });

    const chip = await screen.findByRole('button', { name: 'Source 1' });
    await user.click(chip);
    await screen.findByRole('dialog', { name: 'Source 1' });

    expect(screen.getByRole('button', { name: 'Previous source' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Next source' })).toBeEnabled();
    await waitFor(() =>
      expect(
        document.querySelector('[data-chunk-highlight]')?.textContent,
      ).toBe('First cited passage.'),
    );

    await user.click(screen.getByRole('button', { name: 'Next source' }));

    expect(
      await screen.findByRole('dialog', { name: 'Source 2' }),
    ).toBeInTheDocument();
    await waitFor(() =>
      expect(
        document.querySelector('[data-chunk-highlight]')?.textContent,
      ).toBe('Second cited passage.'),
    );
    expect(screen.getByRole('button', { name: 'Next source' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Previous source' })).toBeEnabled();
    expect(
      fetchMock.mock.calls.filter(([url]) => url === '/api/documents/doc-1/file'),
    ).toHaveLength(1);

    await user.click(screen.getByRole('button', { name: 'Close' }));

    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument(),
    );
    await waitFor(() => expect(chip).toHaveFocus());
  });

  it('closes the source panel when the Ask view is left and shown again', async () => {
    const user = await renderAnsweredSources();
    await user.click(await screen.findByRole('button', { name: 'Source 1' }));
    expect(
      await screen.findByRole('dialog', { name: 'Source 1' }),
    ).toBeInTheDocument();

    await act(async () => {
      window.history.pushState(null, '', '/documents');
      window.dispatchEvent(new PopStateEvent('popstate'));
    });
    expect(
      screen.queryByRole('dialog', { name: 'Source 1' }),
    ).not.toBeInTheDocument();

    await act(async () => {
      window.history.back();
      await new Promise((resolve) => setTimeout(resolve, 0));
    });

    expect(
      await screen.findByRole('heading', { name: 'What changed?' }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole('dialog', { name: 'Source 1' }),
    ).not.toBeInTheDocument();
  });

  it('shows one source card per cited source in marker order below the answer as citations stream in', async () => {
    const { fetchMock, stream } = stubTwoSourceAnswer();
    const user = userEvent.setup();
    renderAsk();

    await ask(user, 'What changed?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(sseFrame('token', { text: 'See [2, 1].' }, 2));
      stream.send(
        sseFrame('citation', { marker: 2, chunk_id: 'chunk-2', document_id: 'doc-2' }, 3),
      );
    });

    await waitFor(() => expect(sourceCards()).toHaveLength(1));
    expect(sourceCards()[0]).toHaveAttribute('data-marker', '2');

    await act(async () => {
      stream.send(
        sseFrame('citation', { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' }, 4),
      );
      stream.send(
        sseFrame('citation', { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' }, 5),
      );
      stream.send(sseFrame('done', { answer: 'See [2, 1].', finish_reason: 'stop' }, 6));
    });

    await waitFor(() => expect(sourceCards()).toHaveLength(2));
    expect(sourceCards().map((card) => card.getAttribute('data-marker'))).toEqual([
      '1',
      '2',
    ]);
    const sourcesRow = document.querySelector('[aria-label="Sources"]');
    expect(sourcesRow).toHaveClass('grid');
    expect(sourcesRow).not.toHaveClass('overflow-x-auto');
    expect(within(sourceCards()[0]).getByText('Tax Guide')).toBeInTheDocument();
    expect(within(sourceCards()[0]).getByText('md')).toBeInTheDocument();
    expect(within(sourceCards()[1]).getByText('Audit Notes')).toBeInTheDocument();
    const answer = screen.getByText(/See \[/);
    expect(
      answer.compareDocumentPosition(sourceCards()[0]) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it('says a source card whose Document is missing is not available', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) => {
      if (url === '/api/answer') return Promise.resolve(stream.response);
      if (url === '/api/documents/doc-1') {
        return Promise.resolve(
          jsonResponse(
            { success: false, error: { code: 1003, message: 'missing' } },
            404,
          ),
        );
      }
      return undefined;
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(sseFrame('token', { text: 'See [1].' }, 2));
      stream.send(
        sseFrame('citation', { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' }, 3),
      );
    });

    await waitFor(() => expect(sourceCards()).toHaveLength(1));
    expect(
      await within(sourceCards()[0]).findByText('Source not available.'),
    ).toBeInTheDocument();

    await act(async () => {
      stream.close();
    });
  });

  it('previews a cited source when its chip is hovered', async () => {
    const user = await renderAnsweredSources();

    await user.hover(await screen.findByRole('button', { name: 'Source 1' }));

    const preview = await waitFor(() => {
      const content = document.querySelector<HTMLElement>(
        '[data-slot="hover-card-content"]',
      );
      expect(content).not.toBeNull();
      return content as HTMLElement;
    });

    expect(within(preview).getByText('Tax Guide')).toBeInTheDocument();
    expect(within(preview).getByText('md')).toBeInTheDocument();
    expect(within(preview).getByText(/The chunk text/)).toBeInTheDocument();
  });

  it('does not show a hover preview from a phone chip', async () => {
    stubMobileViewport();
    const user = await renderAnsweredSources();

    await user.hover(await screen.findByRole('button', { name: 'Source 1' }));
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 300));
    });

    expect(
      document.querySelector('[data-slot="hover-card-content"]'),
    ).not.toBeInTheDocument();
  });

  it('closes the hover preview when a chip opens the source panel', async () => {
    const user = await renderAnsweredSources();
    const chip = await screen.findByRole('button', { name: 'Source 1' });

    await user.hover(chip);
    expect(await screen.findByText(/The chunk text/)).toBeInTheDocument();

    await user.click(chip);

    expect(await screen.findByRole('dialog', { name: 'Source 1' })).toBeInTheDocument();
    expect(
      document.querySelector('[data-slot="hover-card-content"]'),
    ).not.toBeInTheDocument();
  });

  it('closes a hover preview when the Ask view is replaced', async () => {
    const user = await renderAnsweredSources();

    await user.hover(await screen.findByRole('button', { name: 'Source 1' }));
    expect(await screen.findByText(/The chunk text/)).toBeInTheDocument();

    await act(async () => {
      window.history.pushState(null, '', '/documents');
      window.dispatchEvent(new PopStateEvent('popstate'));
    });

    expect(
      document.querySelector('[data-slot="hover-card-content"]'),
    ).not.toBeInTheDocument();
  });

  it('opens the panel from a source card without fetching the source again', async () => {
    const user = await renderAnsweredSources();
    const fetchMock = vi.mocked(fetch);

    await user.hover(await screen.findByRole('button', { name: 'Source 2' }));
    expect(await screen.findByText('The second chunk text.')).toBeInTheDocument();

    await user.click(await screen.findByRole('button', { name: /Audit Notes/ }));

    const dialog = await screen.findByRole('dialog', { name: 'Source 2' });
    await waitFor(() =>
      expect(
        within(dialog).getByText('The second chunk text.'),
      ).toHaveAttribute('data-chunk-highlight'),
    );
    expect(
      fetchMock.mock.calls.filter(([url]) => url === '/api/chunks/chunk-2'),
    ).toHaveLength(1);
    expect(
      fetchMock.mock.calls.filter(([url]) => url === '/api/documents/doc-2'),
    ).toHaveLength(1);
  });

  it('focuses the clicked citation when two turns use the same marker', async () => {
    const firstStream = sseResponse();
    const secondStream = sseResponse();
    let answerCount = 0;
    const fetchMock = stubApiFetch((url) => {
      if (url === '/api/answer') {
        answerCount += 1;
        return Promise.resolve(answerCount === 1 ? firstStream.response : secondStream.response);
      }
      if (url === '/api/chunks/chunk-1') {
        return Promise.resolve(jsonResponse({ success: true, data: chunk }));
      }
      if (url === '/api/documents/doc-1') {
        return Promise.resolve(jsonResponse({ success: true, data: documentInfo }));
      }
      if (url === '/api/documents/doc-1/file') {
        return Promise.resolve(sourceFileResponse(chunkSource));
      }
      return undefined;
    });
    const answerRequestCount = () => answerCalls(fetchMock).length;
    const user = userEvent.setup();
    renderAsk();

    await ask(user, 'First question?');
    await waitFor(() => expect(answerRequestCount()).toBe(1));
    await act(async () => {
      firstStream.send(sseFrame('token', { text: 'First [1].' }, 2));
      firstStream.send(
        sseFrame('citation', { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' }, 3),
      );
      firstStream.send(sseFrame('done', { answer: 'First [1].', finish_reason: 'stop' }, 4));
    });

    await ask(user, 'Second question?');
    await waitFor(() => expect(answerRequestCount()).toBe(2));
    await act(async () => {
      secondStream.send(sseFrame('token', { text: 'Second [1].' }, 2));
      secondStream.send(
        sseFrame('citation', { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' }, 3),
      );
      secondStream.send(sseFrame('done', { answer: 'Second [1].', finish_reason: 'stop' }, 4));
    });

    const sources = await screen.findAllByRole('button', { name: 'Source 1' });
    expect(sources).toHaveLength(2);

    await user.click(sources[1]);
    await screen.findByRole('dialog', { name: 'Source 1' });
    await user.click(screen.getByRole('button', { name: 'Close' }));

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    await waitFor(() => expect(sources[1]).toHaveFocus());
    expect(sources[0]).not.toHaveFocus();
  });

  it('opens the source as a modal bottom sheet on phone without insetting', async () => {
    stubMobileViewport();
    const user = await renderAnsweredSources();
    const inset = document.querySelector('[data-slot="sidebar-inset"]');

    await user.click(await screen.findByRole('button', { name: 'Source 1' }));

    expect(await screen.findByRole('dialog', { name: 'Source 1' })).toBeInTheDocument();
    expect(document.querySelector('[data-slot="sheet-overlay"]')).toBeInTheDocument();
    expect(document.querySelector('[data-slot="sheet-content"]')).toHaveClass('bottom-0');
    expect(inset).not.toHaveClass('pr-(--source-panel-width)');
  });

  it('closes the phone source sheet with Escape and returns focus to the chip', async () => {
    stubMobileViewport();
    const user = await renderAnsweredSources();
    const chip = await screen.findByRole('button', { name: 'Source 1' });

    await user.click(chip);
    expect(
      await screen.findByRole('dialog', { name: 'Source 1' }),
    ).toBeInTheDocument();

    await user.keyboard('{Escape}');

    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument(),
    );
    expect(chip).toHaveFocus();
  });

  it('creates one Conversation and asks every question in it', async () => {
    const firstStream = sseResponse();
    const secondStream = sseResponse();
    let answers = 0;
    const fetchMock = stubApiFetch((url) => {
      if (url !== '/api/answer') return undefined;
      answers += 1;
      return Promise.resolve(answers === 1 ? firstStream.response : secondStream.response);
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user, 'What is the EU AI Act about?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    const urls = fetchMock.mock.calls.map(([url]) => String(url));
    expect(urls.indexOf('/api/conversations')).toBeGreaterThanOrEqual(0);
    expect(urls.indexOf('/api/conversations')).toBeLessThan(urls.indexOf('/api/answer'));
    expect(conversationPosts(fetchMock)).toHaveLength(1);

    const [, firstInit] = answerCalls(fetchMock)[0] as [string, RequestInit];
    expect(JSON.parse(String(firstInit.body))).toEqual({
      query: 'What is the EU AI Act about?',
      debug: false,
      conversation_id: 'conversation-1',
      retrieval_config: { techniques: ['dense', 'query_rewrite'] },
    });
    expect(
      screen.getByRole('button', { name: 'What is the EU AI Act about?' }),
    ).toBeInTheDocument();
    expect(storedConversationList()).toEqual([
      expect.objectContaining({
        id: 'conversation-1',
        title: 'What is the EU AI Act about?',
      }),
    ]);

    await act(async () => {
      firstStream.send(
        sseFrame('done', { answer: 'It regulates AI.', finish_reason: 'stop' }, 2),
      );
    });
    expect(await screen.findByText('It regulates AI.')).toBeInTheDocument();

    await ask(user, 'And when does it apply?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(2));

    expect(conversationPosts(fetchMock)).toHaveLength(1);
    const [, secondInit] = answerCalls(fetchMock)[1] as [string, RequestInit];
    expect(JSON.parse(String(secondInit.body))).toMatchObject({
      query: 'And when does it apply?',
      conversation_id: 'conversation-1',
    });

    await act(async () => {
      secondStream.close();
    });
  });

  it('shows the rewritten query after the answer when it differs from the question', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) => {
      if (url === '/api/answer') return Promise.resolve(stream.response);
      if (url === '/api/conversations/conversation-1') {
        return Promise.resolve(
          jsonResponse({
            success: true,
            data: {
              id: 'conversation-1',
              created_at: '2026-01-01T00:00:00Z',
              turns: [
                {
                  seq: 1,
                  question: 'What is the rate?',
                  rewritten_query: 'What is the standard tax rate?',
                  answer: 'Ten percent.',
                  created_at: '2026-01-01T00:00:00Z',
                },
              ],
            },
          }),
        );
      }
      return undefined;
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(sseFrame('done', { answer: 'Ten percent.', finish_reason: 'stop' }, 2));
    });

    const toggle = await screen.findByRole('button', { name: 'Show rewritten query' });
    expect(screen.queryByText(/Searched for/)).not.toBeInTheDocument();

    await user.click(toggle);

    expect(
      screen.getByText('Searched for: What is the standard tax rate?'),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: 'Hide rewritten query' }),
    ).toBeInTheDocument();
  });

  it('leaves the rewritten-query toggle out when the Conversation cannot be read', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) => {
      if (url === '/api/answer') return Promise.resolve(stream.response);
      if (url === '/api/conversations/conversation-1') {
        return Promise.resolve(
          jsonResponse(
            { success: false, error: { code: 1006, message: 'The store is down.' } },
            500,
          ),
        );
      }
      return undefined;
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(sseFrame('done', { answer: 'Ten percent.', finish_reason: 'stop' }, 2));
    });

    expect(await screen.findByText('Ten percent.')).toBeInTheDocument();
    await waitFor(() => expect(conversationReads(fetchMock)).toHaveLength(1));

    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: 'Show rewritten query' }),
    ).not.toBeInTheDocument();
  });

  it('starts a new Conversation and clears the turns', async () => {
    const firstStream = sseResponse();
    const secondStream = sseResponse();
    let answers = 0;
    const fetchMock = stubApiFetch((url) => {
      if (url !== '/api/answer') return undefined;
      answers += 1;
      return Promise.resolve(answers === 1 ? firstStream.response : secondStream.response);
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user, 'First question?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
    await act(async () => {
      firstStream.send(
        sseFrame('done', { answer: 'First answer.', finish_reason: 'stop' }, 2),
      );
    });
    expect(await screen.findByText('First answer.')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'New conversation' }));

    expect(screen.queryByText('First answer.')).not.toBeInTheDocument();
    expect(
      screen.queryByRole('heading', { name: 'First question?' }),
    ).not.toBeInTheDocument();

    await ask(user, 'Second question?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(2));

    expect(conversationPosts(fetchMock)).toHaveLength(2);
    const [, init] = answerCalls(fetchMock)[1] as [string, RequestInit];
    expect(JSON.parse(String(init.body))).toMatchObject({
      query: 'Second question?',
      conversation_id: 'conversation-2',
    });

    await act(async () => {
      secondStream.close();
    });
  });

  it('aborts a streaming answer when a new Conversation starts', async () => {
    stubApiFetch((url, init) => {
      if (url !== '/api/answer') return undefined;
      return new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener('abort', () => {
          reject(new DOMException('Aborted', 'AbortError'));
        });
      });
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user, 'Slow question?');
    await screen.findByRole('button', { name: 'Stop' });
    await user.click(screen.getByRole('button', { name: 'New conversation' }));

    await waitFor(() =>
      expect(
        screen.queryByRole('heading', { name: 'Slow question?' }),
      ).not.toBeInTheDocument(),
    );
    expect(await screen.findByRole('button', { name: 'Ask' })).toBeInTheDocument();
  });

  it('shows a failed Conversation creation on the turn', async () => {
    const fetchMock = stubApiFetch((url) =>
      url === '/api/conversations'
        ? Promise.resolve(
            jsonResponse(
              {
                success: false,
                error: { code: 1006, message: 'Conversation store unavailable.' },
              },
              500,
            ),
          )
        : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);

    expect(
      await screen.findByText(
        'This answer failed: Conversation store unavailable.',
      ),
    ).toHaveAttribute('role', 'alert');
    expect(answerStatus()).toHaveTextContent('Answer failed');
    await waitFor(() =>
      expect(toastMessages().join(' ')).toContain(
        'Conversation store unavailable.',
      ),
    );
    expect(answerCalls(fetchMock)).toHaveLength(0);
  });

  it('reopens a recent Conversation with its turns, including a withheld one', async () => {
    seedStoredConversation('conversation-1', 'What is the rate?');
    stubApiFetch((url) => {
      if (url !== '/api/conversations/conversation-1') return undefined;
      return Promise.resolve(
        jsonResponse({
          success: true,
          data: {
            id: 'conversation-1',
            created_at: '2026-01-01T00:00:00Z',
            turns: [
              {
                seq: 1,
                question: 'What is the rate?',
                rewritten_query: 'What is the standard tax rate?',
                answer: 'Ten percent.',
                created_at: '2026-01-01T00:00:00Z',
              },
              {
                seq: 2,
                question: 'And the limit?',
                answer: '',
                withheld: true,
                created_at: '2026-01-01T00:00:00Z',
              },
            ],
          },
        }),
      );
    });
    const user = userEvent.setup();
    renderAsk();

    const entry = await screen.findByRole('button', { name: 'What is the rate?' });
    await user.click(entry);

    expect(await screen.findByText('Ten percent.')).toBeInTheDocument();
    expect(entry).toHaveAttribute('data-active', 'true');
    expect(screen.getByText('And the limit?')).toBeInTheDocument();
    expect(
      screen.getByText(
        'This answer is withheld because you can no longer read one of its sources.',
      ),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: 'Show rewritten query' }),
    ).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('continues a reopened Conversation with the same id', async () => {
    seedStoredConversation('conversation-1', 'What is the rate?');
    const stream = sseResponse();
    let reads = 0;
    const fetchMock = stubApiFetch((url) => {
      if (url === '/api/answer') return Promise.resolve(stream.response);
      if (url !== '/api/conversations/conversation-1') return undefined;

      reads += 1;
      const first = {
        seq: 1,
        question: 'What is the rate?',
        answer: 'Ten percent.',
        created_at: '2026-01-01T00:00:00Z',
      };
      const turns =
        reads === 1
          ? [first]
          : [
              first,
              {
                seq: 2,
                question: 'And in 2024?',
                rewritten_query: 'What is the rate in 2024?',
                answer: 'Twelve percent.',
                created_at: '2026-01-01T00:00:00Z',
              },
            ];
      return Promise.resolve(
        jsonResponse({
          success: true,
          data: {
            id: 'conversation-1',
            created_at: '2026-01-01T00:00:00Z',
            turns,
          },
        }),
      );
    });
    const user = userEvent.setup();
    renderAsk();

    await user.click(await screen.findByRole('button', { name: 'What is the rate?' }));
    expect(await screen.findByText('Ten percent.')).toBeInTheDocument();

    await ask(user, 'And in 2024?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    expect(conversationPosts(fetchMock)).toHaveLength(0);
    const [, init] = answerCalls(fetchMock)[0] as [string, RequestInit];
    expect(JSON.parse(String(init.body))).toMatchObject({
      query: 'And in 2024?',
      conversation_id: 'conversation-1',
    });

    await act(async () => {
      stream.send(
        sseFrame('done', { answer: 'Twelve percent.', finish_reason: 'stop' }, 3),
      );
    });

    expect(await screen.findByText('Twelve percent.')).toBeInTheDocument();
    expect(
      await screen.findByRole('button', { name: 'Show rewritten query' }),
    ).toBeInTheDocument();
  });

  it('drops a Conversation that answers 404', async () => {
    seedStoredConversation('conversation-1', 'What is the rate?');
    stubApiFetch((url) =>
      url === '/api/conversations/conversation-1'
        ? Promise.resolve(
            jsonResponse(
              {
                success: false,
                error: { code: 1004, message: 'conversation not found' },
              },
              404,
            ),
          )
        : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await user.click(await screen.findByRole('button', { name: 'What is the rate?' }));

    expect(await screen.findByText(CONVERSATION_GONE_NOTICE)).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: 'What is the rate?' }),
    ).not.toBeInTheDocument();
    expect(storedConversationList()).toEqual([]);
  });

  it('keeps a Conversation and shows the error when reopening fails', async () => {
    seedStoredConversation('conversation-1', 'What is the rate?');
    stubApiFetch((url) =>
      url === '/api/conversations/conversation-1'
        ? Promise.resolve(
            jsonResponse(
              { success: false, error: { code: 1006, message: 'The store is down.' } },
              500,
            ),
          )
        : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await user.click(await screen.findByRole('button', { name: 'What is the rate?' }));

    expect(await screen.findByRole('alert')).toHaveTextContent('The store is down.');
    expect(
      screen.getByRole('button', { name: 'What is the rate?' }),
    ).toBeInTheDocument();
  });

  it('reports a 401 from a Conversation to the app', async () => {
    seedStoredConversation('conversation-1', 'What is the rate?');
    stubApiFetch((url) =>
      url === '/api/conversations/conversation-1'
        ? Promise.resolve(jsonResponse({ error: 'invalid API key' }, 401))
        : undefined,
    );
    const onUnauthorized = vi.fn();
    const user = userEvent.setup();
    renderAsk({ onUnauthorized });

    await user.click(await screen.findByRole('button', { name: 'What is the rate?' }));

    await waitFor(() => expect(onUnauthorized).toHaveBeenCalledTimes(1));
  });

  it('does not show another Principal’s Conversations', async () => {
    seedStoredConversation('conversation-1', 'What is the rate?');
    renderAsk({
      principal: { id: 'principal-2', name: 'bob', operator: false, groups: [] },
    });

    expect(await screen.findByText('No conversations yet')).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: 'What is the rate?' }),
    ).not.toBeInTheDocument();
  });

  it('closes the phone sidebar after a Conversation is picked', async () => {
    stubMobileViewport();
    seedStoredConversation('conversation-1', 'What is the rate?');
    stubApiFetch((url) => {
      if (url !== '/api/conversations/conversation-1') return undefined;
      return Promise.resolve(
        jsonResponse({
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
        }),
      );
    });
    const user = userEvent.setup();
    renderAsk();

    await user.click(screen.getByRole('button', { name: 'Toggle Sidebar' }));
    await user.click(await screen.findByRole('button', { name: 'What is the rate?' }));

    expect(await screen.findByText('Ten percent.')).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: 'Sidebar' })).not.toBeInTheDocument(),
    );
  });

  it('shows the followed-up question’s rewritten query after a stopped turn', async () => {
    const secondStream = sseResponse();
    let answers = 0;
    const fetchMock = stubApiFetch((url, init) => {
      if (url === '/api/answer') {
        answers += 1;
        if (answers === 1) {
          return new Promise<Response>((_resolve, reject) => {
            init?.signal?.addEventListener('abort', () => {
              reject(new DOMException('Aborted', 'AbortError'));
            });
          });
        }
        return Promise.resolve(secondStream.response);
      }
      if (url === '/api/conversations/conversation-1') {
        return Promise.resolve(
          jsonResponse({
            success: true,
            data: {
              id: 'conversation-1',
              created_at: '2026-01-01T00:00:00Z',
              turns: [
                {
                  seq: 1,
                  question: 'First question?',
                  rewritten_query: 'First rewritten query?',
                  answer: 'Stopped answer.',
                  created_at: '2026-01-01T00:00:00Z',
                },
                {
                  seq: 2,
                  question: 'Second question?',
                  rewritten_query: 'Second rewritten query?',
                  answer: 'Second answer.',
                  created_at: '2026-01-01T00:00:00Z',
                },
              ],
            },
          }),
        );
      }
      return undefined;
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user, 'First question?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
    await user.click(await screen.findByRole('button', { name: 'Stop' }));
    expect(await screen.findByText('Stopped.')).toBeInTheDocument();

    await ask(user, 'Second question?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(2));
    await act(async () => {
      secondStream.send(
        sseFrame('done', { answer: 'Second answer.', finish_reason: 'stop' }, 2),
      );
    });

    await user.click(await screen.findByRole('button', { name: 'Show rewritten query' }));

    expect(
      screen.getByText('Searched for: Second rewritten query?'),
    ).toBeInTheDocument();
    expect(
      screen.queryByText('Searched for: First rewritten query?'),
    ).not.toBeInTheDocument();
  });

  it('ignores a Conversation creation that finishes after New', async () => {
    const created = deferred<Response>();
    const stream = sseResponse();
    let creates = 0;
    const fetchMock = stubApiFetch((url, init) => {
      if (url === '/api/answer') return Promise.resolve(stream.response);
      if (url !== '/api/conversations' || init?.method !== 'POST') return undefined;
      creates += 1;
      if (creates === 1) return created.promise;
      return Promise.resolve(
        jsonResponse(
          {
            success: true,
            data: { id: 'conversation-2', created_at: '2026-01-01T00:00:00Z' },
          },
          201,
        ),
      );
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user, 'Slow question?');
    await waitFor(() => expect(conversationPosts(fetchMock)).toHaveLength(1));
    await user.click(screen.getByRole('button', { name: 'New conversation' }));

    await act(async () => {
      created.resolve(
        jsonResponse(
          {
            success: true,
            data: { id: 'conversation-1', created_at: '2026-01-01T00:00:00Z' },
          },
          201,
        ),
      );
    });

    expect(answerCalls(fetchMock)).toHaveLength(0);
    expect(
      screen.queryByRole('heading', { name: 'Slow question?' }),
    ).not.toBeInTheDocument();
    expect(storedConversationList()).toEqual([]);

    await ask(user, 'Fresh question?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
    const [, init] = answerCalls(fetchMock)[0] as [string, RequestInit];
    expect(JSON.parse(String(init.body))).toMatchObject({
      conversation_id: 'conversation-2',
    });
    expect(conversationPosts(fetchMock)).toHaveLength(2);

    await act(async () => {
      stream.close();
    });
  });

  it('ignores a Conversation creation that finishes after a reopen', async () => {
    seedStoredConversation('conversation-b', 'Earlier question?');
    const created = deferred<Response>();
    const fetchMock = stubApiFetch((url) => {
      if (url === '/api/conversations') return created.promise;
      if (url === '/api/conversations/conversation-b') {
        return Promise.resolve(
          jsonResponse({
            success: true,
            data: {
              id: 'conversation-b',
              created_at: '2026-01-01T00:00:00Z',
              turns: [
                {
                  seq: 1,
                  question: 'Earlier question?',
                  answer: 'Earlier answer.',
                  created_at: '2026-01-01T00:00:00Z',
                },
              ],
            },
          }),
        );
      }
      return undefined;
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user, 'Slow question?');
    await waitFor(() => expect(conversationPosts(fetchMock)).toHaveLength(1));

    const entry = await screen.findByRole('button', { name: 'Earlier question?' });
    await user.click(entry);
    expect(await screen.findByText('Earlier answer.')).toBeInTheDocument();

    await act(async () => {
      created.resolve(
        jsonResponse(
          {
            success: true,
            data: { id: 'conversation-1', created_at: '2026-01-01T00:00:00Z' },
          },
          201,
        ),
      );
    });

    expect(entry).toHaveAttribute('data-active', 'true');
    expect(screen.getByText('Earlier answer.')).toBeInTheDocument();
    expect(storedConversationList()).toEqual([
      expect.objectContaining({ id: 'conversation-b' }),
    ]);
    expect(answerCalls(fetchMock)).toHaveLength(0);
  });

  it('keeps the last picked Conversation when reopen reads resolve out of order', async () => {
    seedStoredConversations([
      { id: 'conversation-a', title: 'A question?' },
      { id: 'conversation-b', title: 'B question?' },
    ]);
    const aRead = deferred<Response>();
    stubApiFetch((url) => {
      if (url === '/api/conversations/conversation-a') return aRead.promise;
      if (url === '/api/conversations/conversation-b') {
        return Promise.resolve(
          jsonResponse({
            success: true,
            data: {
              id: 'conversation-b',
              created_at: '2026-01-01T00:00:00Z',
              turns: [
                {
                  seq: 1,
                  question: 'B question?',
                  answer: 'B answer.',
                  created_at: '2026-01-01T00:00:00Z',
                },
              ],
            },
          }),
        );
      }
      return undefined;
    });
    const user = userEvent.setup();
    renderAsk();

    await user.click(await screen.findByRole('button', { name: 'A question?' }));
    await user.click(await screen.findByRole('button', { name: 'B question?' }));
    expect(await screen.findByText('B answer.')).toBeInTheDocument();
    const bEntry = screen.getByRole('button', { name: 'B question?' });
    expect(bEntry).toHaveAttribute('data-active', 'true');

    await act(async () => {
      aRead.resolve(
        jsonResponse({
          success: true,
          data: {
            id: 'conversation-a',
            created_at: '2026-01-01T00:00:00Z',
            turns: [
              {
                seq: 1,
                question: 'A question?',
                answer: 'A answer.',
                created_at: '2026-01-01T00:00:00Z',
              },
            ],
          },
        }),
      );
    });

    expect(screen.getByText('B answer.')).toBeInTheDocument();
    expect(screen.queryByText('A answer.')).not.toBeInTheDocument();
    expect(bEntry).toHaveAttribute('data-active', 'true');
  });

  it('ignores a reopen that finishes after New', async () => {
    seedStoredConversation('conversation-a', 'A question?');
    const aRead = deferred<Response>();
    stubApiFetch((url) =>
      url === '/api/conversations/conversation-a' ? aRead.promise : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    const entry = await screen.findByRole('button', { name: 'A question?' });
    await user.click(entry);
    await user.click(screen.getByRole('button', { name: 'New conversation' }));

    await act(async () => {
      aRead.resolve(
        jsonResponse({
          success: true,
          data: {
            id: 'conversation-a',
            created_at: '2026-01-01T00:00:00Z',
            turns: [
              {
                seq: 1,
                question: 'A question?',
                answer: 'A answer.',
                created_at: '2026-01-01T00:00:00Z',
              },
            ],
          },
        }),
      );
    });

    expect(
      screen.queryByRole('heading', { name: 'A question?' }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole('heading', { name: 'Ask your Documents' }),
    ).toBeInTheDocument();
    expect(entry).not.toHaveAttribute('data-active', 'true');
    expect(storedConversationList()).toEqual([
      expect.objectContaining({ id: 'conversation-a' }),
    ]);
  });

  it('does not replace a newer answer when a reopen read finishes later', async () => {
    seedStoredConversation('conversation-a', 'A question?');
    const aRead = deferred<Response>();
    const stream = sseResponse();
    stubApiFetch((url) => {
      if (url === '/api/conversations/conversation-a') return aRead.promise;
      if (url === '/api/answer') return Promise.resolve(stream.response);
      return undefined;
    });
    const user = userEvent.setup();
    renderAsk();

    await user.click(await screen.findByRole('button', { name: 'A question?' }));
    await ask(user, 'Fresh question?');
    expect(await screen.findByRole('button', { name: 'Stop' })).toBeInTheDocument();

    await act(async () => {
      aRead.resolve(
        jsonResponse({
          success: true,
          data: {
            id: 'conversation-a',
            created_at: '2026-01-01T00:00:00Z',
            turns: [
              {
                seq: 1,
                question: 'A question?',
                answer: 'A answer.',
                created_at: '2026-01-01T00:00:00Z',
              },
            ],
          },
        }),
      );
    });

    expect(screen.getByRole('button', { name: 'Stop' })).toBeInTheDocument();
    expect(screen.queryByText('A answer.')).not.toBeInTheDocument();
    expect(
      screen.queryByRole('heading', { name: 'A question?' }),
    ).not.toBeInTheDocument();

    await act(async () => {
      stream.send(
        sseFrame('done', { answer: 'Fresh answer.', finish_reason: 'stop' }, 2),
      );
    });
    expect(await screen.findByText('Fresh answer.')).toBeInTheDocument();
  });

  it('ignores a failed Conversation creation that arrives after New', async () => {
    const created = deferred<Response>();
    const fetchMock = stubApiFetch((url, init) => {
      if (url !== '/api/conversations' || init?.method !== 'POST') return undefined;
      return created.promise;
    });
    const onUnauthorized = vi.fn();
    const user = userEvent.setup();
    renderAsk({ onUnauthorized });

    await ask(user, 'Slow question?');
    await waitFor(() => expect(conversationPosts(fetchMock)).toHaveLength(1));
    await user.click(screen.getByRole('button', { name: 'New conversation' }));

    await act(async () => {
      created.resolve(jsonResponse({ error: 'invalid API key' }, 401));
    });

    expect(onUnauthorized).not.toHaveBeenCalled();
    expect(answerCalls(fetchMock)).toHaveLength(0);
    expect(
      screen.queryByRole('heading', { name: 'Slow question?' }),
    ).not.toBeInTheDocument();
    expect(storedConversationList()).toEqual([]);
  });

  it('ignores a failed reopen that arrives after a newer question', async () => {
    seedStoredConversation('conversation-a', 'A question?');
    const aRead = deferred<Response>();
    const stream = sseResponse();
    stubApiFetch((url) => {
      if (url === '/api/conversations/conversation-a') return aRead.promise;
      if (url === '/api/answer') return Promise.resolve(stream.response);
      return undefined;
    });
    const user = userEvent.setup();
    renderAsk();

    await user.click(await screen.findByRole('button', { name: 'A question?' }));
    await ask(user, 'Fresh question?');
    expect(await screen.findByRole('button', { name: 'Stop' })).toBeInTheDocument();

    await act(async () => {
      aRead.resolve(
        jsonResponse(
          {
            success: false,
            error: { code: 1006, message: 'The store is down.' },
          },
          500,
        ),
      );
    });

    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Stop' })).toBeInTheDocument();

    await act(async () => {
      stream.send(
        sseFrame('done', { answer: 'Fresh answer.', finish_reason: 'stop' }, 2),
      );
    });
    expect(await screen.findByText('Fresh answer.')).toBeInTheDocument();
  });

  it('drops the open Conversation when its answer answers 404', async () => {
    const stream = sseResponse();
    let answers = 0;
    const fetchMock = stubApiFetch((url) => {
      if (url !== '/api/answer') return undefined;
      answers += 1;
      if (answers === 1) {
        return Promise.resolve(
          jsonResponse(
            {
              success: false,
              error: { code: 1004, message: 'conversation not found' },
            },
            404,
          ),
        );
      }
      return Promise.resolve(stream.response);
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user, 'What is the rate?');

    expect(
      await screen.findByText(CONVERSATION_GONE_NOTICE, { selector: 'p' }),
    ).toBeInTheDocument();
    expect(toastMessages()).toEqual([]);
    expect(
      screen.queryByRole('heading', { name: 'What is the rate?' }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole('heading', { name: 'Ask your Documents' }),
    ).toBeInTheDocument();
    expect(storedConversationList()).toEqual([]);

    await ask(user, 'A fresh question?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(2));
    expect(conversationPosts(fetchMock)).toHaveLength(2);
    const [, init] = answerCalls(fetchMock)[1] as [string, RequestInit];
    expect(JSON.parse(String(init.body))).toMatchObject({
      conversation_id: 'conversation-2',
    });

    await act(async () => {
      stream.close();
    });
  });

  it('drops the open Conversation when the post-done read answers 404', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) => {
      if (url === '/api/answer') return Promise.resolve(stream.response);
      if (url === '/api/conversations/conversation-1') {
        return Promise.resolve(
          jsonResponse(
            {
              success: false,
              error: { code: 1004, message: 'conversation not found' },
            },
            404,
          ),
        );
      }
      return undefined;
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(
        sseFrame('done', { answer: 'Ten percent.', finish_reason: 'stop' }, 2),
      );
    });

    expect(
      await screen.findByText(CONVERSATION_GONE_NOTICE, { selector: 'p' }),
    ).toBeInTheDocument();
    expect(screen.queryByText('Ten percent.')).not.toBeInTheDocument();
    expect(
      screen.queryByRole('heading', { name: 'What is the rate?' }),
    ).not.toBeInTheDocument();
    expect(storedConversationList()).toEqual([]);
  });

  it('drops the turns when reopening the open Conversation answers 404', async () => {
    seedStoredConversation('conversation-1', 'What is the rate?');
    let reads = 0;
    stubApiFetch((url) => {
      if (url !== '/api/conversations/conversation-1') return undefined;
      reads += 1;
      if (reads === 1) {
        return Promise.resolve(
          jsonResponse({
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
          }),
        );
      }
      return Promise.resolve(
        jsonResponse(
          {
            success: false,
            error: { code: 1004, message: 'conversation not found' },
          },
          404,
        ),
      );
    });
    const user = userEvent.setup();
    renderAsk();

    const entry = await screen.findByRole('button', { name: 'What is the rate?' });
    await user.click(entry);
    expect(await screen.findByText('Ten percent.')).toBeInTheDocument();
    expect(
      document.querySelector('[data-slot="answer-activity"]'),
    ).not.toBeInTheDocument();

    await user.click(entry);

    expect(await screen.findByText(CONVERSATION_GONE_NOTICE)).toBeInTheDocument();
    expect(
      screen.queryByRole('heading', { name: 'What is the rate?' }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole('heading', { name: 'Ask your Documents' }),
    ).toBeInTheDocument();
    expect(storedConversationList()).toEqual([]);
  });

  it('shows a skeleton and a hidden Searching label before the first token', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    const article = document.querySelector('article');
    expect(article).toHaveAttribute('aria-busy', 'true');
    expect(answerStatus()).toHaveTextContent('Searching…');
    expect(screen.getAllByText('Searching…').length).toBeGreaterThanOrEqual(1);
    expect(
      article?.querySelectorAll('[data-slot="skeleton"]').length,
    ).toBeGreaterThanOrEqual(2);

    await act(async () => {
      stream.send(sseFrame('token', { text: 'Hello' }, 2));
    });

    expect(answerStatus()).toHaveTextContent('Searching…');
    expect(
      article?.querySelectorAll('[data-slot="skeleton"]').length,
    ).toBe(0);
    expect(article).toHaveAttribute('aria-busy', 'true');

    await act(async () => {
      stream.send(sseFrame('done', { answer: 'Hello', finish_reason: 'stop' }, 3));
    });

    expect(answerStatus()).toHaveTextContent('Answer ready');
    expect(article).toHaveAttribute('aria-busy', 'false');
  });

  it('shows a streaming cursor while streaming and removes it on done', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(sseFrame('token', { text: 'Still writing' }, 2));
    });

    const cursor = document.querySelector('[data-streaming-cursor]');
    expect(cursor).not.toBeNull();
    expect(cursor).toHaveAttribute('aria-hidden', 'true');

    await act(async () => {
      stream.send(sseFrame('done', { answer: 'Finished.', finish_reason: 'stop' }, 3));
    });

    expect(document.querySelector('[data-streaming-cursor]')).toBeNull();
  });

  it('offers example questions that fill the question without sending it', async () => {
    const fetchMock = stubApiFetch();
    const user = userEvent.setup();
    renderAsk();

    expect(
      screen.getByRole('heading', { name: 'Ask your Documents' }),
    ).toBeInTheDocument();
    await user.click(
      screen.getByRole('button', { name: EXAMPLE_QUESTIONS[0] }),
    );

    const textarea = screen.getByLabelText('Question');
    expect(textarea).toHaveValue(EXAMPLE_QUESTIONS[0]);
    expect(textarea).toHaveFocus();
    expect(answerCalls(fetchMock)).toHaveLength(0);
    expect(conversationPosts(fetchMock)).toHaveLength(0);
  });

  it('shows an error toast with Retry and asks the same question once', async () => {
    const streams = [sseResponse(), sseResponse()];
    let answers = 0;
    const fetchMock = stubApiFetch((url) => {
      if (url !== '/api/answer') return undefined;
      const stream = streams[answers];
      answers += 1;
      return Promise.resolve(stream.response);
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user, 'What is the rate?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
    await act(async () => {
      streams[0].send(sseFrame('error', { message: 'generation failed' }, 2));
    });

    expect(
      await screen.findByText('This answer failed: generation failed'),
    ).toHaveAttribute('role', 'alert');
    expect(answerStatus()).toHaveTextContent('Answer failed');
    await waitFor(() =>
      expect(toastMessages().join(' ')).toContain('generation failed'),
    );
    expect(screen.getAllByRole('button', { name: 'Retry' })).toHaveLength(2);

    await user.click(toastRetry());

    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(2));
    const [, init] = answerCalls(fetchMock)[1] as [string, RequestInit];
    expect(JSON.parse(String(init.body))).toMatchObject({
      query: 'What is the rate?',
      conversation_id: 'conversation-1',
    });
    expect(
      screen.getAllByRole('heading', { name: 'What is the rate?' }),
    ).toHaveLength(2);

    await act(async () => {
      streams[1].close();
    });
  });

  it('does nothing when Retry is pressed while another answer streams', async () => {
    const streams = [sseResponse(), sseResponse()];
    let answers = 0;
    const fetchMock = stubApiFetch((url) => {
      if (url !== '/api/answer') return undefined;
      const stream = streams[answers];
      answers += 1;
      return Promise.resolve(stream.response);
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user, 'First question?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
    await act(async () => {
      streams[0].send(sseFrame('error', { message: 'generation failed' }, 2));
    });

    await ask(user, 'Second question?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(2));
    await user.click(toastRetry());

    expect(answerCalls(fetchMock)).toHaveLength(2);

    await act(async () => {
      streams[1].close();
    });
  });

  it('keeps the failed message and Retry after the toast closes', async () => {
    const streams = [sseResponse(), sseResponse()];
    let answers = 0;
    const fetchMock = stubApiFetch((url) => {
      if (url !== '/api/answer') return undefined;
      const stream = streams[answers];
      answers += 1;
      return Promise.resolve(stream.response);
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user, 'What is the rate?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
    await act(async () => {
      streams[0].send(sseFrame('error', { message: 'generation failed' }, 2));
    });
    expect(
      await screen.findByText('This answer failed: generation failed'),
    ).toBeInTheDocument();
    await waitFor(() => expect(toastMessages()).toHaveLength(1));

    toast.dismiss();
    await waitFor(() => expect(toastMessages()).toEqual([]));

    expect(
      screen.getByText('This answer failed: generation failed'),
    ).toBeInTheDocument();
    const article = document.querySelector('article');
    await user.click(
      within(article as HTMLElement).getByRole('button', { name: 'Retry' }),
    );

    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(2));
    const [, init] = answerCalls(fetchMock)[1] as [string, RequestInit];
    expect(JSON.parse(String(init.body))).toMatchObject({
      query: 'What is the rate?',
      conversation_id: 'conversation-1',
    });

    await act(async () => {
      streams[1].close();
    });
  });

  it('shows one toast when a failed turn settles again', async () => {
    await renderFailedAnswer('generation failed');

    await waitFor(() =>
      expect(toastMessages().join(' ')).toContain('generation failed'),
    );
    await waitFor(() => expect(toastMessages()).toHaveLength(1));
    expect(toastMessages()[0]).not.toContain(
      'The answer stream ended before it finished.',
    );
    expect(
      screen.getByText('This answer failed: generation failed'),
    ).toBeInTheDocument();

    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 50));
    });

    expect(toastMessages()).toHaveLength(1);
    expect(toastMessages()[0]).toContain('generation failed');
  });

  it('dismisses a failure toast when a new Conversation starts', async () => {
    const { user } = await renderFailedAnswer();
    await waitFor(() => expect(toastMessages()).toHaveLength(1));

    await user.click(
      screen.getByRole('button', { name: 'New conversation' }),
    );

    await waitFor(() => expect(toastMessages()).toEqual([]));
  });

  it('dismisses a failure toast when a Conversation is reopened', async () => {
    seedStoredConversation('conversation-b', 'Earlier question?');
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) => {
      if (url === '/api/answer') return Promise.resolve(stream.response);
      if (url === '/api/conversations/conversation-b') {
        return Promise.resolve(
          jsonResponse({
            success: true,
            data: {
              id: 'conversation-b',
              created_at: '2026-01-01T00:00:00Z',
              turns: [
                {
                  seq: 1,
                  question: 'Earlier question?',
                  answer: 'Earlier answer.',
                  created_at: '2026-01-01T00:00:00Z',
                },
              ],
            },
          }),
        );
      }
      return undefined;
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
    await act(async () => {
      stream.send(sseFrame('error', { message: 'generation failed' }, 2));
    });
    await screen.findByText('This answer failed: generation failed');
    await waitFor(() => expect(toastMessages()).toHaveLength(1));

    await user.click(
      await screen.findByRole('button', { name: 'Earlier question?' }),
    );

    expect(await screen.findByText('Earlier answer.')).toBeInTheDocument();
    await waitFor(() => expect(toastMessages()).toEqual([]));
  });

  it('does not replay a failure toast after the screen unmounts', async () => {
    const first = await renderFailedAnswer();
    await waitFor(() => expect(toastMessages()).toHaveLength(1));

    first.unmount();
    renderAsk();

    await waitFor(() =>
      expect(screen.queryByText('generation failed')).not.toBeInTheDocument(),
    );
  });

  it('shows no failure toast when the stream fails after unmount', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    const view = renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
    expect(
      await screen.findByRole('button', { name: 'Stop' }),
    ).toBeInTheDocument();

    view.unmount();
    await act(async () => {
      stream.send(sseFrame('error', { message: 'late failure' }, 2));
    });
    renderAsk();

    await waitFor(() =>
      expect(screen.queryByText('late failure')).not.toBeInTheDocument(),
    );
  });

  it('replaces a failure toast when another answer fails', async () => {
    const streams = [sseResponse(), sseResponse()];
    let answers = 0;
    const fetchMock = stubApiFetch((url) => {
      if (url !== '/api/answer') return undefined;
      const stream = streams[answers];
      answers += 1;
      return Promise.resolve(stream.response);
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user, 'First question?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
    await act(async () => {
      streams[0].send(sseFrame('error', { message: 'first failure' }, 2));
    });
    await screen.findByText('This answer failed: first failure');
    await waitFor(() =>
      expect(toastMessages().join(' ')).toContain('first failure'),
    );

    await ask(user, 'Second question?');
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(2));
    await act(async () => {
      streams[1].send(sseFrame('error', { message: 'second failure' }, 2));
    });

    await screen.findByText('This answer failed: second failure');
    await waitFor(() => expect(toastMessages()).toHaveLength(1));
    expect(toastMessages()[0]).toContain('second failure');
    expect(toastMessages()[0]).not.toContain('first failure');
  });

  it('shows a failed marker and a toast when the stream ends before done', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.close();
    });

    expect(
      await screen.findByText(
        'This answer failed: The answer stream ended before it finished.',
      ),
    ).toHaveAttribute('role', 'alert');
    expect(answerStatus()).toHaveTextContent('Answer failed');
    await waitFor(() =>
      expect(toastMessages().join(' ')).toContain(
        'The answer stream ended before it finished.',
      ),
    );
    expect(screen.getAllByRole('button', { name: 'Retry' })).toHaveLength(2);
  });

  it('copies the raw answer with its citation markers', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    const user = await renderAnsweredSources();
    stubClipboard(writeText);
    const copy = await screen.findByRole('button', { name: 'Copy answer' });

    await user.click(copy);

    expect(writeText).toHaveBeenCalledWith('See [1, 2].');
    expect(within(copy).getByText('Copied')).toBeInTheDocument();
    const firstStatus = copyStatus();
    expect(firstStatus).toHaveTextContent('Copied');

    await user.click(copy);

    expect(writeText).toHaveBeenCalledTimes(2);
    const secondStatus = copyStatus();
    expect(secondStatus).not.toBe(firstStatus);
    expect(secondStatus).toHaveTextContent('Copied');
  });

  it('shows a toast when the answer cannot be copied', async () => {
    const user = await renderAnsweredSources();
    stubClipboard(vi.fn().mockRejectedValue(new Error('clipboard blocked')));

    await user.click(
      await screen.findByRole('button', { name: 'Copy answer' }),
    );

    expect(
      await screen.findByText('Could not copy the answer.'),
    ).toBeInTheDocument();
  });

  it('has no Copy button while streaming or after a stop', async () => {
    stubApiFetch((url, init) => {
      if (url !== '/api/answer') return undefined;
      return new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener('abort', () => {
          reject(new DOMException('Aborted', 'AbortError'));
        });
      });
    });
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    expect(
      await screen.findByRole('button', { name: 'Stop' }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: 'Copy answer' }),
    ).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Stop' }));
    expect(await screen.findByText('Stopped.')).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: 'Copy answer' }),
    ).not.toBeInTheDocument();
  });

  it('has no Copy button on an errored turn', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
    await act(async () => {
      stream.send(sseFrame('error', { message: 'generation failed' }, 2));
    });

    expect(
      await screen.findByText('This answer failed: generation failed'),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: 'Copy answer' }),
    ).not.toBeInTheDocument();
  });

  it('has no Copy button on a withheld turn', async () => {
    seedStoredConversation('conversation-1', 'What is the rate?');
    stubApiFetch((url) =>
      url === '/api/conversations/conversation-1'
        ? Promise.resolve(
            jsonResponse({
              success: true,
              data: {
                id: 'conversation-1',
                created_at: '2026-01-01T00:00:00Z',
                turns: [
                  {
                    seq: 1,
                    question: 'What is the rate?',
                    answer: '',
                    withheld: true,
                    created_at: '2026-01-01T00:00:00Z',
                  },
                ],
              },
            }),
          )
        : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await user.click(
      await screen.findByRole('button', { name: 'What is the rate?' }),
    );

    expect(
      await screen.findByText(
        'This answer is withheld because you can no longer read one of its sources.',
      ),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: 'Copy answer' }),
    ).not.toBeInTheDocument();
  });

  it('opens the source panel from the keyboard and Escape returns focus to the chip', async () => {
    const user = await renderOneSourceAnswer();
    const chip = await screen.findByRole('button', { name: 'Source 1' });

    chip.focus();
    await user.keyboard('{Enter}');
    expect(
      await screen.findByRole('dialog', { name: 'Source 1' }),
    ).toBeInTheDocument();

    await user.keyboard('{Escape}');

    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument(),
    );
    expect(chip).toHaveFocus();
  });

  it('tabs from a chip to its source card and then the Copy button', async () => {
    const user = await renderOneSourceAnswer();
    const chip = await screen.findByRole('button', { name: 'Source 1' });
    const card = await screen.findByRole('button', {
      name: 'Source 1: Tax Guide',
    });
    const copy = screen.getByRole('button', { name: 'Copy answer' });

    chip.focus();
    await user.tab();
    expect(card).toHaveFocus();
    await user.tab();
    expect(copy).toHaveFocus();
  });

  it('opens the hover preview when a chip takes focus', async () => {
    await renderOneSourceAnswer();
    const chip = await screen.findByRole('button', { name: 'Source 1' });

    act(() => chip.focus());

    const preview = await waitFor(() => {
      const content = document.querySelector<HTMLElement>(
        '[data-slot="hover-card-content"]',
      );
      expect(content).not.toBeNull();
      return content as HTMLElement;
    });
    expect(within(preview).getByText('Tax Guide')).toBeInTheDocument();
  });

  it('reaches the source panel Close button with Tab on desktop', async () => {
    const user = await renderOneSourceAnswer();
    const chip = await screen.findByRole('button', { name: 'Source 1' });

    chip.focus();
    await user.keyboard('{Enter}');
    const dialog = await screen.findByRole('dialog', { name: 'Source 1' });
    const close = within(dialog).getByRole('button', { name: 'Close' });

    let reached = false;
    for (let step = 0; step < 12 && !reached; step += 1) {
      await user.tab();
      reached = document.activeElement === close;
    }

    expect(reached).toBe(true);
  });

  it('streams a Pipeline Answer activity timeline and collapses it into a summary', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(progressFrame('compact_history', 'started', undefined, 2));
      stream.send(progressFrame('compact_history', 'finished', undefined, 3));
      stream.send(progressFrame('rewrite_query', 'started', undefined, 4));
      stream.send(
        progressFrame('rewrite_query', 'finished', { query: 'the tax rate' }, 5),
      );
      stream.send(progressFrame('search', 'started', { technique: 'dense' }, 6));
      stream.send(
        progressFrame(
          'search',
          'finished',
          { technique: 'dense', sources: 20 },
          7,
        ),
      );
      stream.send(progressFrame('search', 'started', { technique: 'bm25' }, 8));
      stream.send(
        progressFrame(
          'search',
          'finished',
          { technique: 'bm25', sources: 20 },
          9,
        ),
      );
      stream.send(progressFrame('rerank', 'started', undefined, 10));
      stream.send(progressFrame('rerank', 'finished', { sources: 12 }, 11));
      stream.send(progressFrame('generate', 'started', undefined, 12));
    });

    const activity = await screen.findByRole('list', {
      name: 'Answer activity',
    });
    expect(
      within(activity).getByText('Summarizing the conversation'),
    ).toBeInTheDocument();
    expect(within(activity).getByText('Rewriting the question')).toBeInTheDocument();
    expect(within(activity).getByText('the tax rate')).toBeInTheDocument();
    expect(within(activity).getByText('Searching (dense)')).toBeInTheDocument();
    expect(within(activity).getByText('Searching (bm25)')).toBeInTheDocument();
    expect(within(activity).getAllByText('20 sources')).toHaveLength(2);
    expect(within(activity).getByText('Reranking 40 → 12')).toBeInTheDocument();
    expect(within(activity).getByText('Writing the answer')).toBeInTheDocument();
    expect(
      document.querySelector('[data-slot="answer-activity-status"]'),
    ).toHaveTextContent('Writing the answer…');
    expect(
      document.querySelector('[data-slot="answer-activity"] button'),
    ).toBeNull();

    await act(async () => {
      stream.send(sseFrame('token', { text: 'Ten percent.' }, 13));
      stream.send(
        sseFrame('done', { answer: 'Ten percent.', finish_reason: 'stop' }, 14),
      );
    });

    expect(await screen.findByText('Ten percent.')).toBeInTheDocument();
    const toggle = await screen.findByRole('button', {
      name: /^Searched 2 techniques · 12 sources · /,
    });
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(
      screen.queryByRole('list', { name: 'Answer activity' }),
    ).not.toBeInTheDocument();

    await user.click(toggle);

    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(
      screen.getByRole('list', { name: 'Answer activity' }),
    ).toBeInTheDocument();
  });

  it('keeps a failed Pipeline Answer timeline open', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(progressFrame('search', 'started', { technique: 'bm25' }, 2));
      stream.send(progressFrame('search', 'failed', { technique: 'bm25' }, 3));
      stream.send(progressFrame('generate', 'started', undefined, 4));
      stream.send(sseFrame('error', { message: 'generation failed' }, 5));
    });

    expect(
      await screen.findByText('This answer failed: generation failed'),
    ).toBeInTheDocument();
    const activity = screen.getByRole('list', { name: 'Answer activity' });
    expect(within(activity).getByText('Searching (bm25)')).toBeInTheDocument();
    expect(within(activity).getByText('Writing the answer')).toBeInTheDocument();
    expect(within(activity).getAllByText('Failed')).toHaveLength(2);
    const toggle = screen.getByRole('button', {
      name: /^Searched 1 technique · /,
    });
    expect(toggle).toHaveAttribute('aria-expanded', 'true');

    await user.click(toggle);

    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(
      screen.queryByRole('list', { name: 'Answer activity' }),
    ).not.toBeInTheDocument();
  });

  it('keeps a stopped Pipeline Answer timeline open with the step ended', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch((url) =>
      url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(progressFrame('search', 'started', { technique: 'bm25' }, 2));
    });

    const row = (await screen.findByText('Searching (bm25)')).closest(
      '[data-slot="activity-row"]',
    ) as HTMLElement;
    expect(within(row).getByText('Running')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Stop' }));

    expect(await screen.findByText('Stopped.')).toBeInTheDocument();
    expect(within(row).getByText('Ended')).toBeInTheDocument();
    expect(within(row).queryByText('Done')).not.toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: /^Searched 1 technique · / }),
    ).toHaveAttribute('aria-expanded', 'true');
    expect(
      screen.getByRole('list', { name: 'Answer activity' }),
    ).toBeInTheDocument();

    await act(async () => {
      stream.close();
    });
  });

  describe('Agent Answer', () => {
    it('remembers an Agent Answer and asks the next question with it', async () => {
      const stream = sseResponse();
      const fetchMock = stubApiFetch((url) =>
        url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
      );
      const user = userEvent.setup();
      renderAsk();

      expect(screen.getByRole('radio', { name: 'Pipeline' })).toBeChecked();
      await user.click(screen.getByRole('radio', { name: 'Agent' }));

      expect(localStorage.getItem('trelis.answerMode')).toBe('agent');
      expect(screen.getByRole('radio', { name: 'Agent' })).toBeChecked();

      await ask(user);
      await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

      const [, init] = answerCalls(fetchMock)[0] as [string, RequestInit];
      expect(JSON.parse(String(init.body))).toEqual({
        query: 'What is the rate?',
        debug: false,
        conversation_id: 'conversation-1',
        mode: 'agent',
      });

      await act(async () => {
        stream.close();
      });
    });

    it('restores the stored Agent Answer', async () => {
      localStorage.setItem('trelis.answerMode', 'agent');
      stubApiFetch();

      renderAsk();

      expect(screen.getByRole('radio', { name: 'Agent' })).toBeChecked();
      expect(screen.getByRole('radio', { name: 'Pipeline' })).not.toBeChecked();
    });

    it('asks for a Pipeline Answer when the stored choice is unknown', async () => {
      localStorage.setItem('trelis.answerMode', 'deep');
      stubApiFetch();

      renderAsk();

      expect(screen.getByRole('radio', { name: 'Pipeline' })).toBeChecked();
    });

    it('keeps the current answer when the active choice is clicked again', async () => {
      const fetchMock = stubApiFetch();
      const user = userEvent.setup();
      renderAsk();

      await user.click(screen.getByRole('radio', { name: 'Pipeline' }));
      expect(screen.getByRole('radio', { name: 'Pipeline' })).toBeChecked();

      await user.click(screen.getByRole('radio', { name: 'Agent' }));
      await user.click(screen.getByRole('radio', { name: 'Agent' }));

      expect(screen.getByRole('radio', { name: 'Agent' })).toBeChecked();
      expect(localStorage.getItem('trelis.answerMode')).toBe('agent');
      expect(answerCalls(fetchMock)).toHaveLength(0);
    });

    it('shows steps live and opens a step source in the panel', async () => {
      const stream = sseResponse();
      const fetchMock = stubApiFetch((url) => {
        if (url === '/api/answer') return Promise.resolve(stream.response);
        if (url === '/api/chunks/chunk-1') {
          return Promise.resolve(jsonResponse({ success: true, data: chunk }));
        }
        if (url === '/api/documents/doc-1') {
          return Promise.resolve(jsonResponse({ success: true, data: documentInfo }));
        }
        if (url === '/api/documents/doc-1/file') {
          return Promise.resolve(sourceFileResponse(chunkSource));
        }
        return undefined;
      });
      const user = userEvent.setup();
      renderAsk();

      await user.click(screen.getByRole('radio', { name: 'Agent' }));
      await ask(user, 'What changed?');
      await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

      await act(async () => {
        stream.send(toolCallFrame(1, 'call-1', 'chunk_search', {
          query: 'what changed?',
        }));
      });

      const activity = await screen.findByRole('list', {
        name: 'Answer activity',
      });
      expect(
        within(activity).getByText('Calling chunk_search'),
      ).toBeInTheDocument();
      expect(screen.getByText('Waiting for result')).toBeInTheDocument();
      expect(
        document.querySelector('[data-slot="answer-activity-status"]'),
      ).toHaveTextContent('Calling chunk_search…');
      expect(
        screen.queryByRole('button', { name: /tool call/ }),
      ).not.toBeInTheDocument();
      expect(answerStatus()).toHaveTextContent('Calling chunk_search');
      expect(screen.getByText(/"query": "what changed\?"/)).toBeInTheDocument();

      await act(async () => {
        stream.send(
          toolResultFrame([
            { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' },
          ]),
        );
      });

      expect(await screen.findByText('Found 1 source')).toBeInTheDocument();
      await user.click(screen.getByRole('button', { name: 'Source 1' }));

      expect(
        screen.getByRole('button', { name: 'Previous source' }),
      ).toBeDisabled();
      expect(screen.getByRole('button', { name: 'Next source' })).toBeDisabled();
      await waitFor(() =>
        expect(
          document.querySelector('[data-chunk-highlight]')?.textContent,
        ).toContain('The chunk text.'),
      );
      await act(async () => {
        stream.close();
      });
    });

    it('says a step found no sources and shows a step error', async () => {
      const stream = sseResponse();
      const fetchMock = stubApiFetch((url) =>
        url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
      );
      const user = userEvent.setup();
      renderAsk();

      await user.click(screen.getByRole('radio', { name: 'Agent' }));
      await ask(user);
      await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

      await act(async () => {
        stream.send(toolCallFrame());
        stream.send(toolResultFrame([], undefined, 3));
      });
      expect(await screen.findByText('No sources')).toBeInTheDocument();

      await act(async () => {
        stream.send(toolCallFrame(1, 'call-2', 'document_read', { id: 'doc-1' }, 4));
        stream.send(
          sseFrame(
            'tool_result',
            {
              step: 1,
              call_id: 'call-2',
              tool: 'document_read',
              sources: [],
              error: 'document not found',
            },
            5,
          ),
        );
      });

      const failed = await screen.findByText('document not found');
      expect(failed).toHaveClass('text-destructive');
      await act(async () => {
        stream.close();
      });
    });

    it('clips long step arguments until they are expanded', async () => {
      const stream = sseResponse();
      const fetchMock = stubApiFetch((url) =>
        url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
      );
      const user = userEvent.setup();
      renderAsk();

      await user.click(screen.getByRole('radio', { name: 'Agent' }));
      await ask(user);
      await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

      await act(async () => {
        stream.send(
          toolCallFrame(1, 'call-1', 'chunk_search', {
            lines: ['one', 'two', 'three', 'four', 'five', 'six', 'seven'],
          }),
        );
      });

      expect(await screen.findByRole('button', { name: 'Show more' })).toBeInTheDocument();
      expect(screen.queryByText(/"seven"/)).not.toBeInTheDocument();

      await user.click(screen.getByRole('button', { name: 'Show more' }));

      expect(screen.getByText(/"seven"/)).toBeInTheDocument();
      expect(screen.getByRole('button', { name: 'Show less' })).toBeInTheDocument();

      await act(async () => {
        stream.close();
      });
    });

    it('collapses the steps on done and reopens them with the toggle', async () => {
      const stream = sseResponse();
      const fetchMock = stubApiFetch((url) =>
        url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
      );
      const user = userEvent.setup();
      renderAsk();

      await user.click(screen.getByRole('radio', { name: 'Agent' }));
      await ask(user);
      await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

      await act(async () => {
        stream.send(toolCallFrame());
        stream.send(toolResultFrame([]));
        stream.send(sseFrame('done', { answer: 'Done.', finish_reason: 'stop' }, 4));
      });

      expect(await screen.findByText('Done.')).toBeInTheDocument();
      const toggle = await screen.findByRole('button', {
        name: /^1 tool call · /,
      });
      expect(toggle).toHaveAttribute('aria-expanded', 'false');
      expect(screen.queryByText('Calling chunk_search')).not.toBeInTheDocument();

      await user.click(toggle);

      expect(screen.getByText('Calling chunk_search')).toBeInTheDocument();
      expect(toggle).toHaveAttribute('aria-expanded', 'true');
    });

    it('keeps steps apart when a later step repeats its call id', async () => {
      const stream = sseResponse();
      const fetchMock = stubApiFetch((url) =>
        url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
      );
      const user = userEvent.setup();
      renderAsk();

      await user.click(screen.getByRole('radio', { name: 'Agent' }));
      await ask(user);
      await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

      await act(async () => {
        stream.send(toolCallFrame(1, 'call_0', 'chunk_search', { query: 'first' }, 2));
        stream.send(
          sseFrame(
            'tool_result',
            {
              step: 1,
              call_id: 'call_0',
              tool: 'chunk_search',
              sources: [{ marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' }],
            },
            3,
          ),
        );
        stream.send(toolCallFrame(2, 'call_0', 'document_read', { id: 'doc-2' }, 4));
        stream.send(
          sseFrame(
            'tool_result',
            {
              step: 2,
              call_id: 'call_0',
              tool: 'document_read',
              sources: [{ marker: 2, chunk_id: 'chunk-2', document_id: 'doc-2' }],
            },
            5,
          ),
        );
      });

      const activity = await screen.findByRole('list', {
        name: 'Answer activity',
      });
      await waitFor(() =>
        expect(activity.querySelectorAll(':scope > li')).toHaveLength(2),
      );
      const rows = activity.querySelectorAll<HTMLElement>(':scope > li');
      expect(within(rows[0]).getByText('Calling chunk_search')).toBeInTheDocument();
      expect(within(rows[0]).getByText('Found 1 source')).toBeInTheDocument();
      expect(
        within(rows[0]).getByRole('button', { name: 'Source 1' }),
      ).toBeInTheDocument();
      expect(within(rows[1]).getByText('Calling document_read')).toBeInTheDocument();
      expect(within(rows[1]).getByText('Found 1 source')).toBeInTheDocument();
      expect(
        within(rows[1]).getByRole('button', { name: 'Source 2' }),
      ).toBeInTheDocument();

      await act(async () => {
        stream.close();
      });
    });

    it('orders think rows between tool calls and nests a call search', async () => {
      const stream = sseResponse();
      const fetchMock = stubApiFetch((url) =>
        url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
      );
      const user = userEvent.setup();
      renderAsk();

      await user.click(screen.getByRole('radio', { name: 'Agent' }));
      await ask(user);
      await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

      await act(async () => {
        stream.send(toolCallFrame(1, 'call-1', 'chunk_search', { query: 'rate' }, 2));
        stream.send(progressFrame('search', 'started', { technique: 'dense' }, 3));
        stream.send(
          progressFrame(
            'search',
            'finished',
            { technique: 'dense', sources: 2 },
            4,
          ),
        );
        stream.send(
          sseFrame(
            'tool_result',
            {
              step: 1,
              call_id: 'call-1',
              tool: 'chunk_search',
              sources: [{ marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' }],
            },
            5,
          ),
        );
        stream.send(progressFrame('think', 'started', { step: 1 }, 6));
        stream.send(progressFrame('think', 'finished', { step: 1 }, 7));
        stream.send(
          toolCallFrame(2, 'call-2', 'document_read', { id: 'doc-2' }, 8),
        );
      });

      expect(
        document.querySelector('[data-slot="answer-activity-status"]'),
      ).toHaveTextContent('Calling document_read…');

      await act(async () => {
        stream.send(
          sseFrame(
            'tool_result',
            {
              step: 2,
              call_id: 'call-2',
              tool: 'document_read',
              sources: [
                { marker: 2, chunk_id: 'chunk-1', document_id: 'doc-1' },
                { marker: 3, chunk_id: 'chunk-2', document_id: 'doc-2' },
              ],
            },
            9,
          ),
        );
      });

      const activity = await screen.findByRole('list', {
        name: 'Answer activity',
      });
      const rows = activity.querySelectorAll<HTMLElement>(':scope > li');
      expect(rows).toHaveLength(3);
      expect(
        within(rows[0]).getByText('Calling chunk_search'),
      ).toBeInTheDocument();
      expect(within(rows[0]).getByText('Searching (dense)')).toBeInTheDocument();
      expect(within(rows[0]).getByText('2 sources')).toBeInTheDocument();
      expect(
        within(rows[0])
          .getByText('Searching (dense)')
          .compareDocumentPosition(
            within(rows[0]).getByText('Found 1 source'),
          ) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
      expect(
        within(rows[1]).getByText('Thinking (step 1)'),
      ).toBeInTheDocument();
      expect(
        within(rows[2]).getByText('Calling document_read'),
      ).toBeInTheDocument();
      expect(
        document.querySelector('[data-slot="answer-activity-status"]'),
      ).not.toBeInTheDocument();

      await act(async () => {
        stream.send(sseFrame('done', { answer: 'Done.', finish_reason: 'stop' }, 10));
      });

      const toggle = await screen.findByRole('button', {
        name: /^1 step · 2 tool calls · 2 sources · /,
      });
      expect(toggle).toHaveAttribute('aria-expanded', 'false');

      await user.click(toggle);

      expect(
        screen.getByRole('list', { name: 'Answer activity' }),
      ).toBeInTheDocument();
    });

    it('shows the current step in a status line above the answer', async () => {
      const stream = sseResponse();
      const fetchMock = stubApiFetch((url) =>
        url === '/api/answer' ? Promise.resolve(stream.response) : undefined,
      );
      const user = userEvent.setup();
      renderAsk();

      await user.click(screen.getByRole('radio', { name: 'Agent' }));
      await ask(user);
      await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

      await act(async () => {
        stream.send(toolCallFrame());
        stream.send(toolResultFrame([]));
        stream.send(progressFrame('generate', 'started', undefined, 4));
      });

      expect(
        await screen.findByText('Writing the answer', { selector: 'span' }),
      ).toBeInTheDocument();
      expect(
        document.querySelector('[data-slot="answer-activity-status"]'),
      ).toHaveTextContent('Writing the answer…');

      await act(async () => {
        stream.send(sseFrame('token', { text: 'Done.' }, 5));
      });

      expect(screen.getByText('Done.')).toBeInTheDocument();
      expect(
        document.querySelector('[data-slot="answer-activity-status"]'),
      ).toHaveTextContent('Writing the answer…');

      await act(async () => {
        stream.send(
          sseFrame('done', { answer: 'Done.', finish_reason: 'stop' }, 6),
        );
      });

      expect(
        document.querySelector('[data-slot="answer-activity-status"]'),
      ).not.toBeInTheDocument();
    });

    it('retries a failed Agent Answer as an Agent Answer', async () => {
      const streams = [sseResponse(), sseResponse()];
      let answers = 0;
      const fetchMock = stubApiFetch((url) => {
        if (url !== '/api/answer') return undefined;
        const stream = streams[answers];
        answers += 1;
        return Promise.resolve(stream.response);
      });
      const user = userEvent.setup();
      renderAsk();

      await user.click(screen.getByRole('radio', { name: 'Agent' }));
      await ask(user, 'What is the rate?');
      await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
      await act(async () => {
        streams[0].send(sseFrame('error', { message: 'generation failed' }, 2));
      });
      expect(
        await screen.findByText('This answer failed: generation failed'),
      ).toBeInTheDocument();

      await user.click(screen.getByRole('radio', { name: 'Pipeline' }));
      await user.click(screen.getAllByRole('button', { name: 'Retry' })[0]);
      await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(2));

      const [, init] = answerCalls(fetchMock)[1] as [string, RequestInit];
      expect(JSON.parse(String(init.body))).toEqual({
        query: 'What is the rate?',
        debug: false,
        conversation_id: 'conversation-1',
        mode: 'agent',
      });

      await act(async () => {
        streams[1].close();
      });
    });

    it('posts an approval and shows the decision', async () => {
      const { user, stream, fetchMock } = await renderPendingApproval();

      expect(answerStatus()).toHaveTextContent(
        'Tool approval needed: docs__search',
      );
      expect(screen.getByLabelText('Question')).toHaveFocus();
      expect(screen.getByText(/"query": "rate"/)).toBeInTheDocument();

      await user.click(screen.getByRole('button', { name: 'Approve' }));

      await waitFor(() => expect(approvalCall(fetchMock)).toBeDefined());
      const [, init] = approvalCall(fetchMock) as [string, RequestInit];
      expect(JSON.parse(String(init.body))).toEqual({
        decision: 'approve',
        remember: false,
      });
      expect(await screen.findByText('Approved')).toBeInTheDocument();

      await act(async () => {
        stream.close();
      });
    });

    it('sends remember when the box is checked for an approval', async () => {
      const { user, stream, fetchMock } = await renderPendingApproval();

      await user.click(
        screen.getByRole('checkbox', {
          name: 'Allow this tool for the rest of the Conversation',
        }),
      );
      await user.click(screen.getByRole('button', { name: 'Approve' }));

      await waitFor(() => expect(approvalCall(fetchMock)).toBeDefined());
      const [, init] = approvalCall(fetchMock) as [string, RequestInit];
      expect(JSON.parse(String(init.body))).toEqual({
        decision: 'approve',
        remember: true,
      });

      await act(async () => {
        stream.close();
      });
    });

    it('rejects an approval without remember', async () => {
      const { user, stream, fetchMock } = await renderPendingApproval(() =>
        jsonResponse({
          success: true,
          data: approvalPayload({ status: 'rejected' }),
        }),
      );

      await user.click(
        screen.getByRole('checkbox', {
          name: 'Allow this tool for the rest of the Conversation',
        }),
      );
      await user.click(screen.getByRole('button', { name: 'Reject' }));

      await waitFor(() => expect(approvalCall(fetchMock)).toBeDefined());
      const [, init] = approvalCall(fetchMock) as [string, RequestInit];
      expect(JSON.parse(String(init.body))).toEqual({
        decision: 'reject',
        remember: false,
      });
      expect(await screen.findByText('Rejected')).toBeInTheDocument();

      await act(async () => {
        stream.close();
      });
    });

    it('says an approval is no longer pending on a 409', async () => {
      const { user, stream } = await renderPendingApproval(() =>
        jsonResponse(
          {
            success: false,
            error: { code: 1009, message: 'tool approval is no longer pending' },
          },
          409,
        ),
      );

      await user.click(screen.getByRole('button', { name: 'Approve' }));

      expect(
        await screen.findByText('This approval is no longer pending'),
      ).toBeInTheDocument();
      expect(screen.getByRole('button', { name: 'Approve' })).toBeDisabled();
      expect(screen.getByRole('button', { name: 'Reject' })).toBeDisabled();

      await act(async () => {
        stream.close();
      });
    });

    it('shows a failed approval and retries the same decision', async () => {
      let attempts = 0;
      const { user, stream, fetchMock } = await renderPendingApproval(() => {
        attempts += 1;
        if (attempts === 1) {
          return jsonResponse(
            {
              success: false,
              error: { code: 1006, message: 'The store is unavailable.' },
            },
            500,
          );
        }
        return jsonResponse({
          success: true,
          data: approvalPayload({ status: 'approved' }),
        });
      });

      await user.click(screen.getByRole('button', { name: 'Approve' }));
      expect(
        await screen.findByText('The store is unavailable.'),
      ).toBeInTheDocument();

      await user.click(screen.getByRole('button', { name: 'Retry' }));

      await waitFor(() =>
        expect(
          fetchMock.mock.calls.filter(
            ([url]) => String(url) === '/api/tool-approvals/approval-1',
          ),
        ).toHaveLength(2),
      );
      expect(await screen.findByText('Approved')).toBeInTheDocument();

      await act(async () => {
        stream.close();
      });
    });

    it('makes the approval card reachable by Tab without stealing focus', async () => {
      const { user, stream } = await renderPendingApproval();

      const checkbox = screen.getByRole('checkbox', {
        name: 'Allow this tool for the rest of the Conversation',
      });
      expect(screen.getByLabelText('Question')).toHaveFocus();

      let reached = false;
      for (let step = 0; step < 40 && !reached; step += 1) {
        await user.tab();
        reached = document.activeElement === checkbox;
      }

      expect(reached).toBe(true);

      await act(async () => {
        stream.close();
      });
    });

    it('applies tool_approval_resolved as the final status', async () => {
      const { user, stream } = await renderPendingApproval();

      await user.click(screen.getByRole('button', { name: 'Approve' }));
      expect(await screen.findByText('Approved')).toBeInTheDocument();

      await act(async () => {
        stream.send(
          sseFrame(
            'tool_approval_resolved',
            { approval_id: 'approval-1', call_id: 'call-1', status: 'rejected' },
            4,
          ),
        );
      });

      expect(await screen.findByText('Rejected')).toBeInTheDocument();
      expect(screen.queryByRole('button', { name: 'Approve' })).not.toBeInTheDocument();

      await act(async () => {
        stream.close();
      });
    });

    it('disables the approval buttons while the decision is in flight', async () => {
      const decision = deferred<Response>();
      const { user, stream } = await renderPendingApproval(() => decision.promise);

      await user.click(screen.getByRole('button', { name: 'Approve' }));

      expect(screen.getByRole('button', { name: 'Approve' })).toBeDisabled();
      expect(screen.getByRole('button', { name: 'Reject' })).toBeDisabled();

      await act(async () => {
        decision.resolve(
          jsonResponse({
            success: true,
            data: approvalPayload({ status: 'approved' }),
          }),
        );
      });

      expect(await screen.findByText('Approved')).toBeInTheDocument();

      await act(async () => {
        stream.close();
      });
    });

    it('ends a pending approval when the answer fails', async () => {
      const { stream } = await renderPendingApproval();

      await act(async () => {
        stream.send(sseFrame('error', { message: 'generation failed' }, 4));
      });

      expect(
        await screen.findByText('Answer ended', { selector: 'p' }),
      ).toBeInTheDocument();
      expect(screen.getByRole('button', { name: 'Approve' })).toBeDisabled();
      expect(screen.getByRole('button', { name: 'Reject' })).toBeDisabled();
    });

    it('ignores tool events after the answer is stopped', async () => {
      const { user, stream } = await renderPendingApproval();

      await user.click(screen.getByRole('button', { name: 'Stop' }));

      expect(
        await screen.findByText('Stopped', { selector: 'p' }),
      ).toBeInTheDocument();
      expect(screen.getByRole('button', { name: 'Approve' })).toBeDisabled();
      expect(screen.getByRole('button', { name: 'Reject' })).toBeDisabled();

      // The stream keeps sending after Stop; none of the four tool events or
      // a progress event may change the settled turn.
      await act(async () => {
        stream.send(toolCallFrame(2, 'call-2', 'document_read', {}, 4));
        stream.send(
          sseFrame(
            'tool_approval',
            {
              approval_id: 'approval-2',
              step: 1,
              call_id: 'call-1',
              tool: 'docs__search',
              arguments: { query: 'late' },
              expires_at: new Date(Date.now() + 120_000).toISOString(),
            },
            5,
          ),
        );
        stream.send(
          sseFrame(
            'tool_approval_resolved',
            { approval_id: 'approval-1', call_id: 'call-1', status: 'expired' },
            6,
          ),
        );
        stream.send(
          sseFrame(
            'tool_result',
            {
              step: 1,
              call_id: 'call-1',
              tool: 'docs__search',
              sources: [{ marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' }],
            },
            7,
          ),
        );
        stream.send(progressFrame('search', 'started', { technique: 'dense' }, 8));
      });

      expect(screen.queryByText('Calling document_read')).not.toBeInTheDocument();
      expect(screen.queryByText('Searching (dense)')).not.toBeInTheDocument();
      expect(screen.queryByText('Found 1 source')).not.toBeInTheDocument();
      expect(screen.getByText('Stopped', { selector: 'p' })).toBeInTheDocument();
      expect(screen.queryByText(/Expires in/)).not.toBeInTheDocument();
      expect(screen.queryByText('Expired')).not.toBeInTheDocument();
      expect(screen.getByRole('button', { name: 'Approve' })).toBeDisabled();
      expect(screen.getByRole('button', { name: 'Reject' })).toBeDisabled();
      expect(
        document.querySelectorAll('[data-slot="activity-row"]'),
      ).toHaveLength(1);
      expect(
        screen.getByRole('button', { name: /^1 tool call · / }),
      ).toHaveAttribute('aria-expanded', 'true');

      await act(async () => {
        stream.close();
      });
    });

    it('waits for the decision when the expiry has already passed', async () => {
      vi.useFakeTimers();
      try {
        vi.setSystemTime(new Date('2026-01-01T00:01:00Z'));
        const { stream } = await renderPendingApprovalOnFakeClock(
          '2026-01-01T00:00:00Z',
        );

        expect(screen.getByText('Waiting for your decision')).toBeInTheDocument();
        expect(screen.getByRole('button', { name: 'Approve' })).toBeEnabled();

        await act(async () => {
          await vi.advanceTimersByTimeAsync(10_000);
        });

        expect(screen.getByText('Waiting for your decision')).toBeInTheDocument();
        expect(screen.getByRole('button', { name: 'Approve' })).toBeEnabled();

        await act(async () => {
          stream.send(
            sseFrame(
              'tool_approval_resolved',
              { approval_id: 'approval-1', call_id: 'call-1', status: 'expired' },
              4,
            ),
          );
          await flushPromises();
        });

        expect(screen.getByText('Expired')).toBeInTheDocument();
        expect(
          screen.queryByRole('button', { name: 'Approve' }),
        ).not.toBeInTheDocument();

        await act(async () => {
          stream.close();
          await flushPromises();
        });
      } finally {
        vi.useRealTimers();
      }
    });

    it('expires the approval when its countdown reaches zero', async () => {
      vi.useFakeTimers();
      try {
        vi.setSystemTime(new Date('2026-01-01T00:00:00Z'));
        const { stream } = await renderPendingApprovalOnFakeClock(
          '2026-01-01T00:00:03Z',
        );

        expect(screen.getByText('Expires in 0:03')).toBeInTheDocument();

        await act(async () => {
          await vi.advanceTimersByTimeAsync(3100);
        });

        expect(screen.getByText('Expired')).toBeInTheDocument();
        expect(screen.getByRole('button', { name: 'Approve' })).toBeDisabled();
        expect(screen.getByRole('button', { name: 'Reject' })).toBeDisabled();

        await act(async () => {
          stream.close();
          await flushPromises();
        });
      } finally {
        vi.useRealTimers();
      }
    });
  });
});
