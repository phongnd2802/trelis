import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { ApiError } from '../api/client';
import { useIsMobile } from '../hooks/use-mobile';
import { createSourceCache, type SourceCache } from '../sources';
import { blobResponse, deferred, jsonResponse, stubFetch, textResponse } from '../test/http';
import { stubMobileViewport } from '../test/ui';
import type { Chunk, DocumentRow, SelectedSource, SourceRef } from '../types';
import { SourcePanel } from './SourcePanel';

const figureID = '3b0c6b3e-6a4b-5a4c-8c51-0f2a4f0b2c11';

function documentRow(overrides: Partial<DocumentRow> = {}): DocumentRow {
  return {
    id: 'doc-1',
    title: 'Tax Guide',
    file_name: 'tax.md',
    file_type: 'md',
    file_size: 10,
    parse_status: 'completed',
    owned: true,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...overrides,
  };
}

const secondDocument = documentRow({
  id: 'doc-2',
  title: 'Audit Notes',
  file_name: 'audit.md',
});

/** highlightIn returns a Chunk's rune range in text. */
function highlightIn(text: string, content: string): { start: number; end: number } {
  const before = Array.from(text.slice(0, text.indexOf(content))).length;
  return { start: before, end: before + Array.from(content).length };
}

function chunkWith(
  content: string,
  overrides: Partial<Chunk> = {},
): Chunk {
  return {
    id: 'chunk-1',
    document_id: 'doc-1',
    seq: 3,
    content,
    context_header: '',
    start_offset: 0,
    end_offset: Array.from(content).length,
    ...overrides,
  };
}

function chunkInText(
  text: string,
  content: string,
  overrides: Partial<Chunk> = {},
): Chunk {
  const range = highlightIn(text, content);
  return chunkWith(content, {
    start_offset: range.start,
    end_offset: range.end,
    ...overrides,
  });
}

function sourceRef(overrides: Partial<SourceRef> = {}): SourceRef {
  return {
    marker: 1,
    chunkId: 'chunk-1',
    documentId: 'doc-1',
    ...overrides,
  };
}

function sourceWith(overrides: Partial<SelectedSource> = {}): SelectedSource {
  return {
    ...sourceRef(),
    siblings: [],
    ...overrides,
  };
}

/** stubApi answers the given URLS and rejects any other request. */
function stubApi(
  routes: Record<string, () => Promise<Response> | Response>,
) {
  const fetchMock = stubFetch();
  fetchMock.mockImplementation((input: unknown) => {
    const url = String(input);
    const route = routes[url];
    if (route) return Promise.resolve(route());
    return Promise.reject(new Error(`unexpected fetch: ${url}`));
  });
  return fetchMock;
}

function markdownFile(text: string): Response {
  return blobResponse(new Blob([text], { type: 'text/markdown' }));
}

function documentResponse(document: DocumentRow): Response {
  return jsonResponse({ success: true, data: document });
}

function chunkResponse(chunk: Chunk): Response {
  return jsonResponse({ success: true, data: chunk });
}

/** highlightText is the text of every marked run in the preview. */
function highlightText(): string {
  return [...document.querySelectorAll('[data-chunk-highlight]')]
    .map((mark) => mark.textContent ?? '')
    .join(' ');
}

const createObjectURL = vi.fn(() => 'blob:figure-1');
const revokeObjectURL = vi.fn();

beforeEach(() => {
  createObjectURL.mockClear();
  revokeObjectURL.mockClear();
  Object.defineProperty(URL, 'createObjectURL', {
    configurable: true,
    value: createObjectURL,
  });
  Object.defineProperty(URL, 'revokeObjectURL', {
    configurable: true,
    value: revokeObjectURL,
  });
});

interface RenderPanelOptions {
  source?: SelectedSource;
  sources?: SourceCache;
  onUnauthorized?: () => void;
  onSelectSource?: (source: SelectedSource) => void;
}

function renderPanel({
  source = sourceWith(),
  sources,
  onUnauthorized = vi.fn(),
  onSelectSource = vi.fn(),
}: RenderPanelOptions = {}) {
  const cache = sources ?? createSourceCache('secret', onUnauthorized);
  return {
    onUnauthorized,
    onSelectSource,
    ...render(
      <SourcePanel
        apiKey="secret"
        source={source}
        sources={cache}
        onSelectSource={onSelectSource}
        onClose={vi.fn()}
        onUnauthorized={onUnauthorized}
      />,
    ),
  };
}

/**
 * PanelHarness keeps the selected source, as Workspace does, so Prev and Next
 * really move the panel to its neighbour.
 */
function PanelHarness({
  initial,
  sources,
  onUnauthorized = vi.fn(),
}: {
  initial: SelectedSource;
  sources: SourceCache;
  onUnauthorized?: () => void;
}) {
  const [selected, setSelected] = useState(initial);
  return (
    <SourcePanel
      apiKey="secret"
      source={selected}
      sources={sources}
      onSelectSource={setSelected}
      onClose={vi.fn()}
      onUnauthorized={onUnauthorized}
    />
  );
}

describe('SourcePanel', () => {
  it('opens the Document preview with the cited Chunk marked', async () => {
    const text = '# Tax Guide\n\nNote. Pay the tax on time. Done.';
    const content = 'Pay the tax on time.';
    const chunk = chunkInText(text, content);
    stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(chunk),
      '/api/documents/doc-1': () => documentResponse(documentRow()),
      '/api/documents/doc-1/file': () => markdownFile(text),
    });
    renderPanel({ source: sourceWith({ siblings: [sourceRef()] }) });

    expect(
      await screen.findByRole('dialog', { name: 'Source 1' }),
    ).toBeInTheDocument();
    expect(await screen.findByText('Tax Guide (tax.md)')).toBeInTheDocument();
    expect(screen.queryByText(/^pp?\. /)).not.toBeInTheDocument();
    const mark = await screen.findByText(content);
    expect(mark.tagName).toBe('MARK');
    expect(mark).toHaveAttribute('data-chunk-highlight');
  });

  it('shows the cited pages in the header when they are known', async () => {
    const text = '# Tax Guide\n\nPay the tax on time.';
    const chunk = chunkInText(text, 'Pay the tax on time.', { pages: [4, 5] });
    stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(chunk),
      '/api/documents/doc-1': () => documentResponse(documentRow()),
      '/api/documents/doc-1/file': () => markdownFile(text),
    });
    renderPanel();

    expect(await screen.findByText('Tax Guide (tax.md)')).toBeInTheDocument();
    expect(await screen.findByText('pp. 4–5')).toBeInTheDocument();
  });

  it('moves the mark with Next and Previous without fetching the file again', async () => {
    const text = [
      '# Notes',
      '',
      'Intro. First cited passage. Between.',
      'Second cited passage. Between. Third cited passage. End.',
    ].join('\n');
    const first = chunkInText(text, 'First cited passage.', { id: 'chunk-1' });
    const second = chunkInText(text, 'Second cited passage.', {
      id: 'chunk-2',
      seq: 4,
    });
    const third = chunkInText(text, 'Third cited passage.', {
      id: 'chunk-3',
      seq: 5,
    });
    const siblings: SourceRef[] = [
      sourceRef({ marker: 1, chunkId: 'chunk-1' }),
      sourceRef({ marker: 2, chunkId: 'chunk-2' }),
      sourceRef({ marker: 3, chunkId: 'chunk-3' }),
    ];
    const fetchMock = stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(first),
      '/api/chunks/chunk-2': () => chunkResponse(second),
      '/api/chunks/chunk-3': () => chunkResponse(third),
      '/api/documents/doc-1': () => documentResponse(documentRow()),
      '/api/documents/doc-1/file': () => markdownFile(text),
    });
    const sources = createSourceCache('secret', vi.fn());
    const user = userEvent.setup();
    render(
      <PanelHarness
        initial={{ ...siblings[1], siblings }}
        sources={sources}
      />,
    );

    const next = await screen.findByRole('button', { name: 'Next source' });
    const previous = screen.getByRole('button', { name: 'Previous source' });
    await waitFor(() =>
      expect(document.querySelector('[data-chunk-highlight]')?.textContent).toBe(
        'Second cited passage.',
      ),
    );
    expect(next).toBeEnabled();
    expect(previous).toBeEnabled();

    await user.click(next);

    await waitFor(() =>
      expect(document.querySelector('[data-chunk-highlight]')?.textContent).toBe(
        'Third cited passage.',
      ),
    );
    expect(
      screen.getByText(/Second cited passage/).closest('mark'),
    ).toBeNull();
    expect(screen.getByRole('button', { name: 'Next source' })).toBeDisabled();

    await user.click(screen.getByRole('button', { name: 'Previous source' }));
    await user.click(screen.getByRole('button', { name: 'Previous source' }));

    await waitFor(() =>
      expect(document.querySelector('[data-chunk-highlight]')?.textContent).toBe(
        'First cited passage.',
      ),
    );
    expect(screen.getByRole('button', { name: 'Previous source' })).toBeDisabled();
    expect(
      fetchMock.mock.calls.filter(([url]) => url === '/api/documents/doc-1/file'),
    ).toHaveLength(1);
  });

  it('keeps the previous Chunk and its Figures until the next Chunk arrives', async () => {
    const firstContent = `First cited passage. ![Chart](figure:${figureID})`;
    const secondContent = 'Second cited passage.';
    const text = ['# Contract', '', firstContent, '', secondContent].join('\n');
    const first = chunkInText(text, firstContent, { id: 'chunk-1' });
    const second = chunkInText(text, secondContent, {
      id: 'chunk-2',
      seq: 4,
    });
    const nextChunk = deferred<Response>();
    const fetchMock = stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(first),
      '/api/chunks/chunk-2': () => nextChunk.promise,
      '/api/documents/doc-1': () =>
        documentResponse(
          documentRow({
            title: 'Contract',
            file_name: 'contract.docx',
            file_type: 'docx',
          }),
        ),
      '/api/documents/doc-1/file': () => blobResponse(new Blob(['docx'])),
      '/api/documents/doc-1/markdown': () => textResponse(text),
      [`/api/documents/doc-1/figures/${figureID}`]: () =>
        blobResponse(new Blob(['png'], { type: 'image/png' })),
    });
    const sources = createSourceCache('secret', vi.fn());
    const siblings = [
      sourceRef({ marker: 1, chunkId: 'chunk-1' }),
      sourceRef({ marker: 2, chunkId: 'chunk-2' }),
    ];
    const user = userEvent.setup();
    render(
      <PanelHarness
        initial={{ ...siblings[0], siblings }}
        sources={sources}
      />,
    );

    expect(await screen.findByAltText('Chart')).toBeInTheDocument();
    await waitFor(() =>
      expect(highlightText()).toContain('First cited passage.'),
    );

    await user.click(screen.getByRole('button', { name: 'Next source' }));

    expect(highlightText()).toContain('First cited passage.');
    expect(screen.queryByText('Loading source…')).not.toBeInTheDocument();
    expect(screen.getByAltText('Chart')).toBeInTheDocument();
    expect(
      fetchMock.mock.calls.filter(([url]) => url === '/api/documents/doc-1/file'),
    ).toHaveLength(1);
    expect(
      fetchMock.mock.calls.filter(
        ([url]) => url === '/api/documents/doc-1/markdown',
      ),
    ).toHaveLength(1);

    await act(async () => {
      nextChunk.resolve(chunkResponse(second));
    });

    await waitFor(() =>
      expect(highlightText()).toContain('Second cited passage.'),
    );
    await waitFor(() => expect(screen.queryByAltText('Chart')).not.toBeInTheDocument());
    expect(
      fetchMock.mock.calls.filter(([url]) => url === '/api/documents/doc-1/file'),
    ).toHaveLength(1);
    expect(
      fetchMock.mock.calls.filter(
        ([url]) => url === '/api/documents/doc-1/markdown',
      ),
    ).toHaveLength(1);
  });

  it('shows the cited Chunk’s Figures with the API key and their alt text', async () => {
    const text = `Widgets shipped. ![Shipping chart](figure:${figureID}) Closing.`;
    const chunk = chunkInText(text, text);
    const fetchMock = stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(chunk),
      '/api/documents/doc-1': () => documentResponse(documentRow()),
      '/api/documents/doc-1/file': () => markdownFile(text),
      [`/api/documents/doc-1/figures/${figureID}`]: () =>
        blobResponse(
          new Blob([new Uint8Array([137, 80, 78, 71])], { type: 'image/png' }),
        ),
    });
    renderPanel({ source: sourceWith({ siblings: [sourceRef()] }) });

    const image = await screen.findByAltText('Shipping chart');
    expect(image).toHaveAttribute('src', 'blob:figure-1');
    expect(screen.getByText('Shipping chart')).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith(
      `/api/documents/doc-1/figures/${figureID}`,
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer secret' }),
      }),
    );
  });

  it('says a Figure that answers 404 is not available', async () => {
    const text = `![Missing](figure:${figureID})`;
    stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(chunkInText(`Chart. ${text}`, text)),
      '/api/documents/doc-1': () => documentResponse(documentRow()),
      '/api/documents/doc-1/file': () => markdownFile(`Chart. ${text}`),
      [`/api/documents/doc-1/figures/${figureID}`]: () =>
        jsonResponse(
          { success: false, error: { code: 1003, message: 'Figure not found' } },
          404,
        ),
    });
    renderPanel({ source: sourceWith({ siblings: [sourceRef()] }) });

    expect(await screen.findByText('Figure not available')).toBeInTheDocument();
    expect(screen.getByText('Missing')).toBeInTheDocument();
  });

  it('reports a 401 from a Figure to the app', async () => {
    const text = `![Chart](figure:${figureID})`;
    stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(chunkInText(`Chart. ${text}`, text)),
      '/api/documents/doc-1': () => documentResponse(documentRow()),
      '/api/documents/doc-1/file': () => markdownFile(`Chart. ${text}`),
      [`/api/documents/doc-1/figures/${figureID}`]: () =>
        jsonResponse({ error: 'invalid API key' }, 401),
    });
    const onUnauthorized = vi.fn();
    renderPanel({
      source: sourceWith({ siblings: [sourceRef()] }),
      onUnauthorized,
    });

    await waitFor(() => expect(onUnauthorized).toHaveBeenCalledTimes(1));
    expect(screen.getByText('Figure not available')).toBeInTheDocument();
  });

  it('shows a Document titled by its file name once', async () => {
    const text = 'Chunk text.';
    stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(chunkInText(text, text)),
      '/api/documents/doc-1': () =>
        documentResponse(documentRow({ title: 'tax.md' })),
      '/api/documents/doc-1/file': () => markdownFile(text),
    });
    renderPanel({ source: sourceWith({ siblings: [sourceRef()] }) });

    expect(await screen.findByText('tax.md')).toBeInTheDocument();
    expect(screen.queryByText('tax.md (tax.md)')).not.toBeInTheDocument();
  });

  it('says a missing Chunk is not available in an alert', async () => {
    stubApi({
      '/api/chunks/chunk-1': () =>
        jsonResponse(
          { success: false, error: { code: 1004, message: 'chunk not found' } },
          404,
        ),
      '/api/documents/doc-1': () => documentResponse(documentRow()),
    });
    renderPanel({ source: sourceWith({ siblings: [sourceRef()] }) });

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Source not available.',
    );
  });

  it('signs out on a 401 without showing an error alert', async () => {
    stubApi({
      '/api/chunks/chunk-1': () => jsonResponse({ error: 'invalid API key' }, 401),
      '/api/documents/doc-1': () =>
        jsonResponse({ error: 'invalid API key' }, 401),
    });
    const onUnauthorized = vi.fn();
    renderPanel({
      source: sourceWith({ siblings: [sourceRef()] }),
      onUnauthorized,
    });

    await waitFor(() => expect(onUnauthorized).toHaveBeenCalledTimes(1));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('does not show one source’s Figures after opening another Document', async () => {
    const firstContent = `First chunk text. ![First chart](figure:${figureID})`;
    const firstText = `Before. ${firstContent} After.`;
    const secondContent = 'Second chunk text.';
    const secondText = `Before. ${secondContent} After.`;
    const fetchMock = stubApi({
      '/api/chunks/chunk-1': () =>
        chunkResponse(chunkInText(firstText, firstContent)),
      '/api/documents/doc-1': () => documentResponse(documentRow()),
      '/api/documents/doc-1/file': () => markdownFile(firstText),
      [`/api/documents/doc-1/figures/${figureID}`]: () =>
        blobResponse(new Blob(['png'], { type: 'image/png' })),
      '/api/chunks/chunk-2': () =>
        chunkResponse(
          chunkInText(secondText, secondContent, {
            id: 'chunk-2',
            document_id: 'doc-2',
            seq: 4,
          }),
        ),
      '/api/documents/doc-2': () => documentResponse(secondDocument),
      '/api/documents/doc-2/file': () => markdownFile(secondText),
    });
    const sources = createSourceCache('secret', vi.fn());
    const { rerender } = render(
      <SourcePanel
        key="doc-1"
        apiKey="secret"
        source={sourceWith({ siblings: [sourceRef()] })}
        sources={sources}
        onSelectSource={vi.fn()}
        onClose={vi.fn()}
        onUnauthorized={vi.fn()}
      />,
    );

    expect(await screen.findByAltText('First chart')).toBeInTheDocument();

    // Workspace keys the panel by Document id, so another Document mounts a
    // fresh panel rather than reusing this one's Chunk and Figures.
    rerender(
      <SourcePanel
        key="doc-2"
        apiKey="secret"
        source={sourceWith({
          marker: 2,
          chunkId: 'chunk-2',
          documentId: 'doc-2',
          siblings: [
            sourceRef({ marker: 2, chunkId: 'chunk-2', documentId: 'doc-2' }),
          ],
        })}
        sources={sources}
        onSelectSource={vi.fn()}
        onClose={vi.fn()}
        onUnauthorized={vi.fn()}
      />,
    );

    expect(screen.queryByAltText('First chart')).not.toBeInTheDocument();
    expect(await screen.findByText(secondContent)).toHaveAttribute(
      'data-chunk-highlight',
    );
    expect(screen.queryByAltText('First chart')).not.toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalledWith(
      `/api/documents/doc-2/figures/${figureID}`,
      expect.anything(),
    );
  });

  it('revokes the object URL when the panel unmounts', async () => {
    const text = `![Chart](figure:${figureID})`;
    stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(chunkInText(`Chart. ${text}`, text)),
      '/api/documents/doc-1': () => documentResponse(documentRow()),
      '/api/documents/doc-1/file': () => markdownFile(`Chart. ${text}`),
      [`/api/documents/doc-1/figures/${figureID}`]: () =>
        blobResponse(new Blob(['png'], { type: 'image/png' })),
    });
    const { unmount } = renderPanel({
      source: sourceWith({ siblings: [sourceRef()] }),
    });

    await screen.findByAltText('Chart');
    unmount();

    expect(revokeObjectURL).toHaveBeenCalledWith('blob:figure-1');
  });

  it('opens a modal bottom sheet at phone width from the first render', async () => {
    stubMobileViewport();
    const text = 'Phone chunk text.';
    stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(chunkInText(text, text)),
      '/api/documents/doc-1': () => documentResponse(documentRow()),
      '/api/documents/doc-1/file': () => markdownFile(text),
    });

    const firstValues: boolean[] = [];
    function MobileProbe() {
      firstValues.push(useIsMobile());
      return null;
    }

    render(
      <>
        <MobileProbe />
        <SourcePanel
          apiKey="secret"
          source={sourceWith({ siblings: [sourceRef()] })}
          sources={createSourceCache('secret', vi.fn())}
          onSelectSource={vi.fn()}
          onClose={vi.fn()}
          onUnauthorized={vi.fn()}
        />
      </>,
    );

    expect(firstValues[0]).toBe(true);
    expect(
      await screen.findByRole('dialog', { name: 'Source 1' }),
    ).toBeInTheDocument();
    expect(document.querySelector('[data-slot="sheet-overlay"]')).toBeInTheDocument();
    expect(document.querySelector('[data-slot="sheet-content"]')).toHaveClass('bottom-0');
  });

  it('shows a source skeleton with its accessible loading text', async () => {
    const content = 'Loaded chunk text.';
    const text = `Before. ${content} After.`;
    const chunkRead = deferred<Response>();
    stubApi({
      '/api/chunks/chunk-1': () => chunkRead.promise,
      '/api/documents/doc-1': () => documentResponse(documentRow()),
      '/api/documents/doc-1/file': () => markdownFile(text),
    });
    renderPanel({ source: sourceWith({ siblings: [sourceRef()] }) });

    expect(screen.getByText('Loading source…')).toHaveClass('sr-only');
    expect(document.querySelector('[data-slot="skeleton"]')).not.toBeNull();

    await act(async () => {
      chunkRead.resolve(chunkResponse(chunkInText(text, content)));
    });

    expect(await screen.findByText(content)).toHaveAttribute(
      'data-chunk-highlight',
    );
    expect(screen.queryByText('Loading source…')).not.toBeInTheDocument();
  });

  it('shows a Document skeleton with its accessible loading text', async () => {
    const text = 'Chunk text.';
    const documentRead = deferred<Response>();
    stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(chunkInText(text, text)),
      '/api/documents/doc-1': () => documentRead.promise,
      '/api/documents/doc-1/file': () => markdownFile(text),
    });
    renderPanel({ source: sourceWith({ siblings: [sourceRef()] }) });

    expect(await screen.findByText('Loading Document…')).toHaveClass('sr-only');
    expect(document.querySelector('[data-slot="skeleton"]')).not.toBeNull();

    await act(async () => {
      documentRead.resolve(documentResponse(documentRow()));
    });

    expect(await screen.findByText('Tax Guide (tax.md)')).toBeInTheDocument();
    expect(screen.queryByText('Loading Document…')).not.toBeInTheDocument();
  });

  it('shows a Figure skeleton with its accessible loading text', async () => {
    const text = `![Chart](figure:${figureID})`;
    const figureRead = deferred<Response>();
    stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(chunkInText(`Chart. ${text}`, text)),
      '/api/documents/doc-1': () => documentResponse(documentRow()),
      '/api/documents/doc-1/file': () => markdownFile(`Chart. ${text}`),
      [`/api/documents/doc-1/figures/${figureID}`]: () => figureRead.promise,
    });
    renderPanel({ source: sourceWith({ siblings: [sourceRef()] }) });

    expect(await screen.findByText('Loading Figure…')).toHaveClass('sr-only');
    expect(document.querySelector('[data-slot="skeleton"]')).not.toBeNull();

    await act(async () => {
      figureRead.resolve(
        blobResponse(new Blob(['png'], { type: 'image/png' })),
      );
    });

    expect(await screen.findByAltText('Chart')).toBeInTheDocument();
    expect(screen.queryByText('Loading Figure…')).not.toBeInTheDocument();
  });

  it('falls back to the Source File and calls out a Chunk whose Markdown is not stored', async () => {
    const text = 'Cited words.';
    stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(chunkInText(text, text)),
      '/api/documents/doc-1': () =>
        documentResponse(
          documentRow({ file_name: 'slides.pptx', file_type: 'pptx' }),
        ),
      '/api/documents/doc-1/markdown': () =>
        jsonResponse(
          { success: false, error: { code: 1005, message: 'markdown not stored' } },
          404,
        ),
    });
    renderPanel({ source: sourceWith({ siblings: [sourceRef()] }) });

    const original = await screen.findByRole('radio', { name: 'Original' });
    await waitFor(() =>
      expect(original).toHaveAttribute('aria-checked', 'true'),
    );
    expect(
      await screen.findByText("Preview isn't available for .pptx files."),
    ).toBeInTheDocument();
    expect(screen.getByText('Cited Chunk')).toBeInTheDocument();
    expect(screen.getByText(text)).toBeInTheDocument();
    expect(document.querySelector('mark')).toBeNull();
  });

  it('traps focus inside the phone sheet', async () => {
    stubMobileViewport();
    const text = 'Phone chunk text.';
    stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(chunkInText(text, text)),
      '/api/documents/doc-1': () => documentResponse(documentRow()),
      '/api/documents/doc-1/file': () => markdownFile(text),
    });
    const user = userEvent.setup();
    renderPanel({ source: sourceWith({ siblings: [sourceRef()] }) });

    const dialog = await screen.findByRole('dialog', { name: 'Source 1' });
    await waitFor(() =>
      expect(dialog.contains(document.activeElement)).toBe(true),
    );

    await user.tab();
    expect(dialog.contains(document.activeElement)).toBe(true);
  });
});

describe('SourcePanel errors', () => {
  it('keeps the Document preview when only the Figure fails', async () => {
    const text = `![Chart](figure:${figureID}) Text.`;
    stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(chunkInText(text, text)),
      '/api/documents/doc-1': () => documentResponse(documentRow()),
      '/api/documents/doc-1/file': () => markdownFile(text),
      [`/api/documents/doc-1/figures/${figureID}`]: () =>
        Promise.reject(new ApiError('figure unavailable', 500)),
    });
    renderPanel({ source: sourceWith({ siblings: [sourceRef()] }) });

    expect(await screen.findByText('Figure not available')).toBeInTheDocument();
    expect(await screen.findByText('Tax Guide (tax.md)')).toBeInTheDocument();
  });
});

describe('SourcePanel neighbours', () => {
  it('shows each neighbour’s marker in the header', async () => {
    const text = 'One. Two.';
    stubApi({
      '/api/chunks/chunk-1': () => chunkResponse(chunkInText(text, 'One.')),
      '/api/documents/doc-1': () => documentResponse(documentRow()),
      '/api/documents/doc-1/file': () => markdownFile(text),
    });
    const siblings = [
      sourceRef({ marker: 1, chunkId: 'chunk-1' }),
      sourceRef({ marker: 2, chunkId: 'chunk-2' }),
    ];
    renderPanel({
      source: sourceWith({ marker: 2, chunkId: 'chunk-1', siblings }),
    });

    const dialog = await screen.findByRole('dialog', { name: 'Source 2' });
    expect(within(dialog).getByText('[2]')).toBeInTheDocument();
  });
});
