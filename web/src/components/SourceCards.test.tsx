import { render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import { createSourceCache } from '../sources';
import { jsonResponse, stubFetch } from '../test/http';
import type { Chunk, Citation, DocumentRow } from '../types';
import { SourceCards } from './SourceCards';

const citation: Citation = {
  marker: 1,
  chunk_id: 'chunk-1',
  document_id: 'doc-1',
};

const documentRow: DocumentRow = {
  id: 'doc-1',
  title: 'Tax Guide',
  file_name: 'tax.pdf',
  file_type: 'pdf',
  file_size: 10,
  parse_status: 'completed',
  owned: true,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
};

function chunkWith(pages?: number[]): Chunk {
  return {
    id: 'chunk-1',
    document_id: 'doc-1',
    seq: 0,
    content: 'Cited words.',
    context_header: '',
    start_offset: 0,
    end_offset: 12,
    pages,
  };
}

function stubSource(chunk: Chunk) {
  const fetchMock = stubFetch();
  fetchMock.mockImplementation((input: unknown) => {
    const url = String(input);
    if (url === '/api/documents/doc-1') {
      return Promise.resolve(
        jsonResponse({ success: true, data: documentRow }),
      );
    }
    if (url === '/api/chunks/chunk-1') {
      return Promise.resolve(jsonResponse({ success: true, data: chunk }));
    }
    return Promise.reject(new Error(`unexpected fetch: ${url}`));
  });
}

function renderCards() {
  return render(
    <SourceCards
      citations={[citation]}
      sources={createSourceCache('secret', vi.fn())}
      onOpenSource={vi.fn()}
    />,
  );
}

describe('SourceCards', () => {
  it('shows the cited pages next to the file type when they are known', async () => {
    stubSource(chunkWith([4, 5]));
    renderCards();

    expect(await screen.findByText('pdf · pp. 4–5')).toBeInTheDocument();
  });

  it('shows only the file type when the pages are unknown', async () => {
    stubSource(chunkWith());
    renderCards();

    expect(await screen.findByText('pdf')).toBeInTheDocument();
    expect(screen.queryByText(/· p/)).not.toBeInTheDocument();
  });
});
