import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { jsonResponse, sseFrame, sseResponse, stubFetch } from '../test/http';
import { stubMobileViewport } from '../test/ui';
import { AskScreen } from './AskScreen';

const chunk = {
  id: 'chunk-1',
  document_id: 'doc-1',
  seq: 3,
  content: 'The chunk text.\nSecond line.',
  context_header: 'Section A',
  start_offset: 0,
  end_offset: 33,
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

const secondChunk = {
  ...chunk,
  id: 'chunk-2',
  document_id: 'doc-2',
  seq: 4,
  content: 'The second chunk text.',
  context_header: '',
  end_offset: 22,
};

const secondDocumentInfo = {
  ...documentInfo,
  id: 'doc-2',
  title: 'Audit Notes',
  file_name: 'audit.md',
};

const principal = { id: 'principal-1', name: 'alice', operator: false, groups: [] };

function answerCalls(fetchMock: ReturnType<typeof stubFetch>) {
  return fetchMock.mock.calls.filter(([url]) => String(url) === '/api/answer');
}

/** Stubs fetch with an empty Documents page for the sidebar, then handler. */
function stubApiFetch(
  handler?: (url: string, init?: RequestInit) => Promise<Response> | undefined,
) {
  const fetchMock = stubFetch();
  fetchMock.mockImplementation((input: unknown, init?: RequestInit) => {
    const url = String(input);
    if (url.startsWith('/api/documents?page=')) {
      return Promise.resolve(jsonResponse({ success: true, data: [], total: 0 }));
    }
    return (
      handler?.(url, init) ??
      Promise.reject(new Error(`unexpected fetch: ${url}`))
    );
  });
  return fetchMock;
}

function renderAsk() {
  return render(
    <AskScreen
      apiKey="secret"
      principal={principal}
      onSignOut={vi.fn()}
      onUnauthorized={vi.fn()}
    />,
  );
}

async function ask(user: ReturnType<typeof userEvent.setup>, question = 'What is the rate?') {
  await user.type(screen.getByLabelText('Question'), question);
  await user.click(screen.getByRole('button', { name: 'Ask' }));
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
    if (url === '/api/chunks/chunk-2') {
      return Promise.resolve(jsonResponse({ success: true, data: secondChunk }));
    }
    if (url === '/api/documents/doc-2') {
      return Promise.resolve(jsonResponse({ success: true, data: secondDocumentInfo }));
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

function sourceCards(): HTMLElement[] {
  return Array.from(document.querySelectorAll<HTMLElement>('[data-slot="source-card"]'));
}

describe('AskScreen', () => {
  it('submits with Enter', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch(() => Promise.resolve(stream.response));
    const user = userEvent.setup();
    renderAsk();

    await user.type(screen.getByLabelText('Question'), 'What is the rate?{Enter}');

    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));
    const [, init] = answerCalls(fetchMock)[0] as [string, RequestInit];
    expect(JSON.parse(String(init.body))).toEqual({
      query: 'What is the rate?',
      debug: false,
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
    expect(screen.getByRole('button', { name: 'Ask' })).toBeInTheDocument();
  });

  it('shows a token while the stream is still open', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch(() => Promise.resolve(stream.response));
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
    const fetchMock = stubApiFetch(() => Promise.resolve(stream.response));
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

  it('replaces the streamed text with the cleaned answer on done', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch(() => Promise.resolve(stream.response));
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
    const fetchMock = stubApiFetch(() => Promise.resolve(stream.response));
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

  it('shows the message of a JSON failure before the stream starts', async () => {
    const fetchMock = stubApiFetch(() =>
      Promise.resolve(
        jsonResponse(
          { success: false, error: { code: 1006, message: 'model provider rejected the call' } },
          502,
        ),
      ),
    );
    const user = userEvent.setup();
    renderAsk();

    await ask(user);

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'model provider rejected the call',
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
    });
  });

  it('shows an error frame and keeps the text streamed so far', async () => {
    const stream = sseResponse();
    const fetchMock = stubApiFetch(() => Promise.resolve(stream.response));
    const user = userEvent.setup();
    renderAsk();

    await ask(user);
    await waitFor(() => expect(answerCalls(fetchMock)).toHaveLength(1));

    await act(async () => {
      stream.send(sseFrame('token', { text: 'Partial answer' }, 2));
      stream.send(sseFrame('error', { message: 'generation failed' }, 3));
    });

    expect(await screen.findByText('Partial answer')).toBeInTheDocument();
    expect(await screen.findByRole('alert')).toHaveTextContent('generation failed');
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

    expect(await screen.findByText(/The chunk text/)).toBeInTheDocument();
    expect(screen.getByText('Section A')).toBeInTheDocument();
    expect(screen.getByText('Chunk 3')).toBeInTheDocument();
    expect(screen.getByText('Tax Guide (tax.md)')).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/chunks/chunk-1',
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
    stubApiFetch(() =>
      Promise.resolve(jsonResponse({ error: 'invalid API key' }, 401)),
    );
    const onUnauthorized = vi.fn();
    const user = userEvent.setup();
    render(
      <AskScreen
        apiKey="secret"
        principal={principal}
        onSignOut={vi.fn()}
        onUnauthorized={onUnauthorized}
      />,
    );

    await ask(user);

    await waitFor(() => expect(onUnauthorized).toHaveBeenCalledTimes(1));
  });

  it('signs out from the header', async () => {
    stubApiFetch();
    const onSignOut = vi.fn();
    const user = userEvent.setup();
    render(
      <AskScreen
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
    expect(await screen.findByText(/The chunk text/)).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Source 2' }));

    expect(await screen.findByRole('dialog', { name: 'Source 2' })).toBeInTheDocument();
    expect(await screen.findByText('The second chunk text.')).toBeInTheDocument();

    const sourceTwo = screen.getByRole('button', { name: 'Source 2' });
    await user.click(screen.getByRole('button', { name: 'Close' }));

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    await waitFor(() => expect(sourceTwo).toHaveFocus());
    expect(inset).not.toHaveClass('pr-(--source-panel-width)');
    expect(screen.getByRole('button', { name: 'Source 1' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Source 2' })).toBeInTheDocument();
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

  it('opens the panel from a source card without fetching the source again', async () => {
    const user = await renderAnsweredSources();
    const fetchMock = vi.mocked(fetch);

    await user.hover(await screen.findByRole('button', { name: 'Source 2' }));
    expect(await screen.findByText('The second chunk text.')).toBeInTheDocument();

    await user.click(await screen.findByRole('button', { name: /Audit Notes/ }));

    const dialog = await screen.findByRole('dialog', { name: 'Source 2' });
    expect(within(dialog).getByText('The second chunk text.')).toBeInTheDocument();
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
});
