import { render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { jsonResponse, stubFetch } from '../test/http';
import { stubMobileViewport } from '../test/ui';
import { useIsMobile } from '../hooks/use-mobile';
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
});
