import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { deferred, jsonResponse, stubFetch } from '../test/http';
import { stubMobileViewport } from '../test/ui';
import { useIsMobile } from '../hooks/use-mobile';
import { createSourceCache } from '../sources';
import { ChunkPanel } from './ChunkPanel';

const figureID = '3b0c6b3e-6a4b-5a4c-8c51-0f2a4f0b2c11';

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

const secondDocumentInfo = {
  ...documentInfo,
  id: 'doc-2',
  title: 'Audit Notes',
  file_name: 'audit.md',
};

function chunkWith(content: string) {
  return {
    id: 'chunk-1',
    document_id: 'doc-1',
    seq: 3,
    content,
    context_header: '',
    start_offset: 0,
    end_offset: content.length,
    created_at: '2026-01-01T00:00:00Z',
  };
}

function secondChunkWith(content: string) {
  return {
    ...chunkWith(content),
    id: 'chunk-2',
    document_id: 'doc-2',
    seq: 4,
  };
}

function blobResponse(body: Blob, contentType: string): Response {
  return {
    ok: true,
    status: 200,
    headers: { get: () => contentType } as unknown as Headers,
    blob: async () => body,
    text: async () => '',
  } as unknown as Response;
}

const createObjectURL = vi.fn(() => 'blob:figure-1');
const revokeObjectURL = vi.fn();

beforeEach(() => {
  Object.defineProperty(URL, 'createObjectURL', { configurable: true, value: createObjectURL });
  Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, value: revokeObjectURL });
});

function renderPanel(onUnauthorized = vi.fn()) {
  return {
    onUnauthorized,
    ...render(
      <ChunkPanel
        apiKey="secret"
        source={{ marker: 1, chunkId: 'chunk-1', documentId: 'doc-1' }}
        sources={createSourceCache('secret', onUnauthorized)}
        onClose={vi.fn()}
        onUnauthorized={onUnauthorized}
      />,
    ),
  };
}

function figuresFetch(content: string, figureResponse: () => Promise<Response>) {
  const fetchMock = stubFetch();
  fetchMock.mockImplementation((input: unknown) => {
    const url = String(input);
    if (url === '/api/chunks/chunk-1') {
      return Promise.resolve(jsonResponse({ success: true, data: chunkWith(content) }));
    }
    if (url === '/api/documents/doc-1') {
      return Promise.resolve(jsonResponse({ success: true, data: documentInfo }));
    }
    if (url === `/api/documents/doc-1/figures/${figureID}`) {
      return figureResponse();
    }
    return Promise.reject(new Error(`unexpected fetch: ${url}`));
  });
  return fetchMock;
}

describe('ChunkPanel figures', () => {
  it('loads a cited Figure with the API key and shows it with its alt text', async () => {
    const fetchMock = figuresFetch(
      `Widgets shipped. ![Shipping chart](figure:${figureID}) Closing.`,
      () =>
        Promise.resolve(
          blobResponse(new Blob([new Uint8Array([137, 80, 78, 71])], { type: 'image/png' }), 'image/png'),
        ),
    );
    renderPanel();

    const image = await screen.findByAltText('Shipping chart');
    expect(image).toHaveAttribute('src', 'blob:figure-1');
    expect(screen.getByText('Shipping chart')).toBeInTheDocument();
    expect(screen.getByText(/\[Figure: Shipping chart\]/)).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith(
      `/api/documents/doc-1/figures/${figureID}`,
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer secret' }),
      }),
    );
  });

  it('renders the Chunk as Markdown and shows raw HTML as text', async () => {
    figuresFetch(
      [
        '## Section',
        '',
        '| a | b |',
        '| - | - |',
        '| 1 | 2 |',
        '',
        '<script>alert("x")</script>',
      ].join('\n'),
      () => Promise.reject(new Error('unexpected figure')),
    );
    renderPanel();

    expect(await screen.findByRole('heading', { name: 'Section' })).toBeInTheDocument();
    expect(screen.getByRole('table')).toBeInTheDocument();
    expect(document.body.querySelector('script')).toBeNull();
    expect(document.body.textContent).toContain('<script>alert("x")</script>');
  });

  it('says a Figure that answers 404 is not available', async () => {
    figuresFetch(`![Missing](figure:${figureID})`, () =>
      Promise.resolve(
        jsonResponse(
          { success: false, error: { code: 1003, message: 'Figure not found' } },
          404,
        ),
      ),
    );
    renderPanel();

    expect(await screen.findByText('Figure not available')).toBeInTheDocument();
    expect(screen.getByText('Missing')).toBeInTheDocument();
  });

  it('reports a 401 from a Figure to the app', async () => {
    const onUnauthorized = vi.fn();
    figuresFetch(`![Chart](figure:${figureID})`, () =>
      Promise.resolve(jsonResponse({ error: 'invalid API key' }, 401)),
    );
    renderPanel(onUnauthorized);

    await waitFor(() => expect(onUnauthorized).toHaveBeenCalledTimes(1));
    expect(screen.getByText('Figure not available')).toBeInTheDocument();
  });

  it('shows an ingested Document titled by its file name once', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockImplementation((input: unknown) => {
      const url = String(input);
      if (url === '/api/chunks/chunk-1') {
        return Promise.resolve(
          jsonResponse({ success: true, data: chunkWith('Chunk text.') }),
        );
      }
      if (url === '/api/documents/doc-1') {
        return Promise.resolve(
          jsonResponse({
            success: true,
            data: { ...documentInfo, title: 'tax.md' },
          }),
        );
      }
      return Promise.reject(new Error(`unexpected fetch: ${url}`));
    });
    renderPanel();

    expect(await screen.findByText('tax.md')).toBeInTheDocument();
    expect(screen.queryByText('tax.md (tax.md)')).not.toBeInTheDocument();
  });

  it('signs out on a 401 without showing an error alert', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockImplementation((input: unknown) => {
      const url = String(input);
      if (url === '/api/chunks/chunk-1' || url === '/api/documents/doc-1') {
        return Promise.resolve(jsonResponse({ error: 'invalid API key' }, 401));
      }
      return Promise.reject(new Error(`unexpected fetch: ${url}`));
    });
    const onUnauthorized = vi.fn();
    renderPanel(onUnauthorized);

    await waitFor(() => expect(onUnauthorized).toHaveBeenCalledTimes(1));

    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('does not show one source’s Chunk or Figures after switching to another', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockImplementation((input: unknown) => {
      const url = String(input);
      if (url === '/api/chunks/chunk-1') {
        return Promise.resolve(
          jsonResponse({
            success: true,
            data: chunkWith(`First chunk text. ![First chart](figure:${figureID})`),
          }),
        );
      }
      if (url === '/api/documents/doc-1') {
        return Promise.resolve(jsonResponse({ success: true, data: documentInfo }));
      }
      if (url === '/api/chunks/chunk-2') {
        return Promise.resolve(
          jsonResponse({ success: true, data: secondChunkWith('Second chunk text.') }),
        );
      }
      if (url === '/api/documents/doc-2') {
        return Promise.resolve(jsonResponse({ success: true, data: secondDocumentInfo }));
      }
      if (url === `/api/documents/doc-1/figures/${figureID}`) {
        return Promise.resolve(
          blobResponse(new Blob(['png'], { type: 'image/png' }), 'image/png'),
        );
      }
      return Promise.reject(new Error(`unexpected fetch: ${url}`));
    });
    const onUnauthorized = vi.fn();
    const sources = createSourceCache('secret', onUnauthorized);
    const panelProps = {
      apiKey: 'secret',
      sources,
      onClose: vi.fn(),
      onUnauthorized,
    };
    const { rerender } = render(
      <ChunkPanel
        {...panelProps}
        source={{ marker: 1, chunkId: 'chunk-1', documentId: 'doc-1' }}
      />,
    );

    expect(await screen.findByAltText('First chart')).toBeInTheDocument();
    expect(screen.getByText(/First chunk text/)).toBeInTheDocument();

    rerender(
      <ChunkPanel
        {...panelProps}
        source={{ marker: 2, chunkId: 'chunk-2', documentId: 'doc-2' }}
      />,
    );

    expect(screen.queryByText(/First chunk text/)).not.toBeInTheDocument();
    expect(screen.queryByAltText('First chart')).not.toBeInTheDocument();
    expect(await screen.findByText('Second chunk text.')).toBeInTheDocument();
    expect(screen.queryByText(/First chunk text/)).not.toBeInTheDocument();
    expect(screen.queryByAltText('First chart')).not.toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalledWith(
      `/api/documents/doc-2/figures/${figureID}`,
      expect.anything(),
    );
  });

  it('revokes the object URL when the panel unmounts', async () => {
    figuresFetch(`![Chart](figure:${figureID})`, () =>
      Promise.resolve(blobResponse(new Blob(['png'], { type: 'image/png' }), 'image/png')),
    );
    const { unmount } = renderPanel();

    await screen.findByAltText('Chart');
    unmount();

    expect(revokeObjectURL).toHaveBeenCalledWith('blob:figure-1');
  });

  it('opens a modal bottom sheet at phone width from the first render', async () => {
    stubMobileViewport();
    figuresFetch('Phone chunk text.', () => Promise.reject(new Error('unexpected figure')));

    const firstValues: boolean[] = [];
    function MobileProbe() {
      firstValues.push(useIsMobile());
      return null;
    }

    render(
      <>
        <MobileProbe />
        <ChunkPanel
          apiKey="secret"
          source={{ marker: 1, chunkId: 'chunk-1', documentId: 'doc-1' }}
          sources={createSourceCache('secret', vi.fn())}
          onClose={vi.fn()}
          onUnauthorized={vi.fn()}
        />
      </>,
    );

    expect(firstValues[0]).toBe(true);
    expect(await screen.findByRole('dialog', { name: 'Source 1' })).toBeInTheDocument();
    expect(document.querySelector('[data-slot="sheet-overlay"]')).toBeInTheDocument();
    expect(document.querySelector('[data-slot="sheet-content"]')).toHaveClass('bottom-0');
  });

  it('shows a source skeleton with its accessible loading text', async () => {
    const chunkRead = deferred<Response>();
    const fetchMock = stubFetch();
    fetchMock.mockImplementation((input: unknown) => {
      const url = String(input);
      if (url === '/api/chunks/chunk-1') return chunkRead.promise;
      if (url === '/api/documents/doc-1') {
        return Promise.resolve(jsonResponse({ success: true, data: documentInfo }));
      }
      return Promise.reject(new Error(`unexpected fetch: ${url}`));
    });
    renderPanel();

    expect(screen.getByText('Loading source…')).toHaveClass('sr-only');
    expect(document.querySelector('[data-slot="skeleton"]')).not.toBeNull();

    await act(async () => {
      chunkRead.resolve(
        jsonResponse({ success: true, data: chunkWith('Loaded chunk text.') }),
      );
    });

    expect(await screen.findByText(/Loaded chunk text/)).toBeInTheDocument();
    expect(screen.queryByText('Loading source…')).not.toBeInTheDocument();
  });

  it('shows a Document skeleton with its accessible loading text', async () => {
    const documentRead = deferred<Response>();
    const fetchMock = stubFetch();
    fetchMock.mockImplementation((input: unknown) => {
      const url = String(input);
      if (url === '/api/chunks/chunk-1') {
        return Promise.resolve(
          jsonResponse({ success: true, data: chunkWith('Chunk text.') }),
        );
      }
      if (url === '/api/documents/doc-1') return documentRead.promise;
      return Promise.reject(new Error(`unexpected fetch: ${url}`));
    });
    renderPanel();

    expect(await screen.findByText('Loading Document…')).toHaveClass('sr-only');
    expect(document.querySelector('[data-slot="skeleton"]')).not.toBeNull();

    await act(async () => {
      documentRead.resolve(
        jsonResponse({ success: true, data: documentInfo }),
      );
    });

    expect(await screen.findByText('Tax Guide (tax.md)')).toBeInTheDocument();
    expect(screen.queryByText('Loading Document…')).not.toBeInTheDocument();
  });

  it('shows a Figure skeleton with its accessible loading text', async () => {
    const figureRead = deferred<Response>();
    figuresFetch(`![Chart](figure:${figureID})`, () => figureRead.promise);
    renderPanel();

    expect(await screen.findByText('Loading Figure…')).toHaveClass('sr-only');
    expect(document.querySelector('[data-slot="skeleton"]')).not.toBeNull();

    await act(async () => {
      figureRead.resolve(
        blobResponse(new Blob(['png'], { type: 'image/png' }), 'image/png'),
      );
    });

    expect(await screen.findByAltText('Chart')).toBeInTheDocument();
    expect(screen.queryByText('Loading Figure…')).not.toBeInTheDocument();
  });

  it('traps focus inside the phone sheet', async () => {
    stubMobileViewport();
    figuresFetch('Phone chunk text.', () =>
      Promise.reject(new Error('unexpected figure')),
    );
    const user = userEvent.setup();
    renderPanel();

    const dialog = await screen.findByRole('dialog', { name: 'Source 1' });
    await waitFor(() =>
      expect(dialog.contains(document.activeElement)).toBe(true),
    );

    await user.tab();
    expect(dialog.contains(document.activeElement)).toBe(true);
  });
});
