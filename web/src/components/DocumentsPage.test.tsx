import { useState } from 'react';
import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import {
  blobResponse,
  deferred,
  jsonResponse,
  sseFrame,
  sseResponse,
  stubFetch,
  type ControlledStream,
} from '../test/http';
import { getDocument, installPdfTestStubs, pdfDocument, pdfPage } from '../test/pdfjs';
import type { PageChange } from '../hooks/useRoute';
import type {
  DocumentRow,
  IngestEvent,
  Principal,
} from '../types';
import { DocumentsPage } from './DocumentsPage';

vi.mock('pdfjs-dist', () => import('../test/pdfjs'));

const principal: Principal = {
  id: 'principal-1',
  name: 'alice',
  operator: false,
  groups: [],
};

const createObjectURL = vi.fn();
const revokeObjectURL = vi.fn();

beforeEach(() => {
  installPdfTestStubs();
  createObjectURL.mockReset();
  revokeObjectURL.mockReset();
  getDocument.mockReset();
  Object.defineProperty(URL, 'createObjectURL', {
    configurable: true,
    value: createObjectURL,
  });
  Object.defineProperty(URL, 'revokeObjectURL', {
    configurable: true,
    value: revokeObjectURL,
  });
});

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

function noContent(): Response {
  return {
    ok: true,
    status: 204,
    headers: { get: () => null } as unknown as Headers,
    text: async () => '',
  } as unknown as Response;
}

interface FetchOptions {
  page?: DocumentRow[];
  pages?: Record<number, DocumentRow[]>;
  pageResponses?: Record<number, Promise<Response>>;
  pageFailures?: Record<number, number>;
  reloadResponse?: { page: number; response: Promise<Response> };
  total?: number;
  upload?: DocumentRow;
  uploadResponse?: Promise<Response>;
  uploadError?: { status: number; body: unknown };
  duplicateOf?: DocumentRow;
  deleteError?: { status: number; body: unknown };
  refreshError?: { status: number; body: unknown };
}

function stubDocuments(options: FetchOptions) {
  const fetchMock = stubFetch();
  const stream = sseResponse();
  const deleted = new Set<string>();
  const pageFailures = { ...options.pageFailures };
  let eventCalls = 0;
  fetchMock.mockImplementation((input: unknown, init?: RequestInit) => {
    const url = String(input);
    const method = init?.method ?? 'GET';
    if (method === 'GET' && url.startsWith('/api/documents?')) {
      if (deleted.size > 0 && options.refreshError) {
        return Promise.resolve(
          jsonResponse(options.refreshError.body, options.refreshError.status),
        );
      }
      const params = new URL(url, 'http://test').searchParams;
      const page = Number(params.get('page'));
      if (pageFailures[page]) {
        pageFailures[page] -= 1;
        return Promise.resolve(
          jsonResponse(
            { success: false, error: { code: 1006, message: 'The list failed.' } },
            500,
          ),
        );
      }
      if (options.pageResponses?.[page]) return options.pageResponses[page];
      if (deleted.size > 0 && options.reloadResponse?.page === page) {
        return options.reloadResponse.response;
      }
      const total = (options.total ?? (options.page ?? []).length) - deleted.size;
      const source = options.pages
        ? options.pages[page] ?? []
        : options.page ?? [];
      const rows = source.filter((document) => !deleted.has(document.id));
      return Promise.resolve(jsonResponse({ success: true, data: rows, total }));
    }
    if (method === 'POST' && url === '/api/documents') {
      if (options.uploadResponse) return options.uploadResponse;
      if (options.duplicateOf) {
        return Promise.resolve(
          jsonResponse(
            {
              success: false,
              message: 'Document already exists: note.md',
              data: options.duplicateOf,
              code: 'duplicate_document',
            },
            409,
          ),
        );
      }
      if (options.uploadError) {
        return Promise.resolve(
          jsonResponse(options.uploadError.body, options.uploadError.status),
        );
      }
      return Promise.resolve(jsonResponse({ success: true, data: options.upload }));
    }
    if (method === 'GET' && url.endsWith('/file')) {
      return Promise.resolve(
        blobResponse(
          new Blob(['# Tax rules\n\nBody.'], { type: 'text/markdown' }),
        ),
      );
    }
    if (method === 'GET' && url.endsWith('/events')) {
      eventCalls += 1;
      const documentID = url.slice('/api/documents/'.length, -'/events'.length);
      if (eventCalls > 1 || deleted.has(documentID)) {
        return Promise.resolve(
          jsonResponse(
            { success: false, error: { code: 1003, message: 'Document not found' } },
            404,
          ),
        );
      }
      return Promise.resolve(stream.response);
    }
    if (method === 'DELETE' && url.startsWith('/api/documents/')) {
      if (options.deleteError) {
        return Promise.resolve(
          jsonResponse(options.deleteError.body, options.deleteError.status),
        );
      }
      deleted.add(url.slice('/api/documents/'.length));
      return Promise.resolve(noContent());
    }
    return Promise.reject(new Error(`unexpected fetch: ${method} ${url}`));
  });
  return { fetchMock, stream, eventCalls: () => eventCalls };
}

interface RenderPageOptions {
  page?: number;
  active?: boolean;
  onPageChange?: PageChange;
  onUnauthorized?: () => void;
}

function documentsPage({
  page = 1,
  active = true,
  onPageChange = vi.fn(),
  onUnauthorized = vi.fn(),
}: RenderPageOptions = {}) {
  return (
    <DocumentsPage
      apiKey="secret"
      principal={principal}
      active={active}
      page={page}
      onPageChange={onPageChange}
      onUnauthorized={onUnauthorized}
    />
  );
}

function renderPage(options: RenderPageOptions = {}) {
  return render(documentsPage(options));
}

/** PagedDocumentsPage keeps the opened page in state, as Workspace does. */
function PagedDocumentsPage({ initialPage = 1 }: { initialPage?: number }) {
  const [page, setPage] = useState(initialPage);
  return (
    <DocumentsPage
      apiKey="secret"
      principal={principal}
      active
      page={page}
      onPageChange={setPage}
      onUnauthorized={vi.fn()}
    />
  );
}

/** QuickPageChange offers page changes outside the pager, as Back/Forward do. */
function QuickPageChange() {
  const [page, setPage] = useState(1);
  return (
    <div>
      <button type="button" onClick={() => setPage(3)}>
        Go to page 3
      </button>
      <DocumentsPage
        apiKey="secret"
        principal={principal}
        active
        page={page}
        onPageChange={setPage}
        onUnauthorized={vi.fn()}
      />
    </div>
  );
}

function row(id: string): HTMLElement {
  return document.querySelector(`[data-document-id="${id}"]`) as HTMLElement;
}

function ingestFrame(
  type: IngestEvent['type'],
  detail: Record<string, unknown>,
  id: number,
): string {
  return sseFrame(
    type,
    {
      document_id: 'doc-new',
      upload_id: 'upload-1',
      type,
      detail,
      created_at: '2026-01-01T00:00:00Z',
    },
    id,
  );
}

async function uploadFromPage(
  user: ReturnType<typeof userEvent.setup>,
  stream: ControlledStream,
  fetchMock: ReturnType<typeof stubFetch>,
) {
  await user.upload(
    screen.getByLabelText('Source File'),
    new File(['hello'], 'note.md', { type: 'text/markdown' }),
  );
  await user.click(screen.getByRole('button', { name: 'Upload' }));
  await waitFor(() =>
    expect(fetchMock.mock.calls.some(([url]) => url === '/api/documents')).toBe(true),
  );
  await waitFor(() =>
    expect(
      fetchMock.mock.calls.some(([url]) => String(url) === '/api/documents/doc-new/events'),
    ).toBe(true),
  );
  return stream;
}

describe('DocumentsPage', () => {
  it('lists each readable Document with its status and a failed parse reason', async () => {
    stubDocuments({
      page: [
        documentRow('doc-1', { title: 'Tax Guide', parse_status: 'completed' }),
        documentRow('doc-2', {
          title: 'Audit Notes',
          parse_status: 'failed',
          parse_error: 'The file is not readable.',
          owned: false,
        }),
        documentRow('doc-3', { title: 'Draft Rules', parse_status: 'pending' }),
        documentRow('doc-4', { title: 'Long Report', parse_status: 'processing' }),
      ],
      total: 4,
    });
    renderPage();

    expect(await screen.findByText('Tax Guide')).toBeInTheDocument();
    expect(within(row('doc-1')).getByText('Completed')).toBeInTheDocument();
    expect(within(row('doc-2')).getByText('Failed')).toBeInTheDocument();
    expect(within(row('doc-2')).getByText('The file is not readable.')).toBeInTheDocument();
    expect(within(row('doc-3')).getByText('Pending')).toBeInTheDocument();
    expect(within(row('doc-4')).getByText('Processing')).toBeInTheDocument();
  });

  it('shows the table columns with the total and who owns each Document', async () => {
    const createdAt = '2026-01-01T00:00:00Z';
    stubDocuments({
      page: [
        documentRow('doc-1', {
          title: 'Tax Guide',
          owned: true,
          file_type: 'md',
          file_size: 2048,
          created_at: createdAt,
        }),
        documentRow('doc-2', {
          title: 'Audit Notes',
          owned: false,
          file_type: 'pdf',
          file_size: 10,
          created_at: createdAt,
        }),
      ],
      total: 2,
    });
    renderPage();

    expect(await screen.findByText('Tax Guide')).toBeInTheDocument();
    expect(screen.getByText('2 Documents')).toBeInTheDocument();
    for (const column of ['Title', 'Status', 'Type', 'Size', 'Uploaded', 'Owner']) {
      expect(
        screen.getByRole('columnheader', { name: column }),
      ).toBeInTheDocument();
    }

    expect(within(row('doc-1')).getByText('Tax Guide')).toHaveAttribute(
      'title',
      'Tax Guide',
    );
    expect(within(row('doc-1')).getAllByText('You').length).toBeGreaterThan(0);
    expect(
      within(row('doc-1')).queryByText('Shared with you'),
    ).not.toBeInTheDocument();
    expect(
      within(row('doc-2')).getAllByText('Shared with you').length,
    ).toBeGreaterThan(0);
    expect(within(row('doc-2')).queryByText('You')).not.toBeInTheDocument();
    expect(
      within(row('doc-1')).getAllByText('2.0 KB').length,
    ).toBeGreaterThan(0);
    expect(
      within(row('doc-1')).getAllByText(new Date(createdAt).toLocaleDateString())
        .length,
    ).toBeGreaterThan(0);
  });

  it('pages through the Documents and fetches only the opened page', async () => {
    const firstPage = Array.from({ length: 20 }, (_, index) =>
      documentRow(`doc-${index + 1}`, { title: `Document ${index + 1}` }),
    );
    const secondPage = [documentRow('doc-21', { title: 'Document 21' })];
    const { fetchMock } = stubDocuments({
      pages: { 1: firstPage, 2: secondPage },
      total: 21,
    });
    const user = userEvent.setup();
    render(<PagedDocumentsPage />);

    expect(await screen.findByText('Document 1')).toBeInTheDocument();
    expect(screen.getByText('Showing 1–20 of 21')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Previous page' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Page 1' })).toHaveAttribute(
      'aria-current',
      'page',
    );
    const scrolled = document.querySelector('.overflow-y-auto') as HTMLElement;
    scrolled.scrollTop = 120;

    await user.click(screen.getByRole('button', { name: 'Page 2' }));

    expect(await screen.findByText('Document 21')).toBeInTheDocument();
    expect(scrolled.scrollTop).toBe(0);
    expect(screen.queryByText('Document 1')).not.toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/documents?page=2&page_size=20',
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer secret' }),
      }),
    );
    expect(screen.getByText('Showing 21–21 of 21')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Page 2' })).toHaveAttribute(
      'aria-current',
      'page',
    );
    expect(screen.getByRole('button', { name: 'Next page' })).toBeDisabled();

    await user.click(screen.getByRole('button', { name: 'Previous page' }));
    expect(await screen.findByText('Document 1')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Next page' }));
    expect(await screen.findByText('Document 21')).toBeInTheDocument();
  });

  it('hides the pager when every Document fits on one page', async () => {
    stubDocuments({
      page: [documentRow('doc-1', { title: 'Tax Guide' })],
      total: 6,
    });
    renderPage();

    await screen.findByText('Tax Guide');

    expect(
      screen.queryByRole('navigation', { name: 'Pagination' }),
    ).not.toBeInTheDocument();
    expect(screen.queryByText(/^Showing /)).not.toBeInTheDocument();
  });

  it('shows only the loading message while the first list load is pending', async () => {
    const firstPage = deferred<Response>();
    stubDocuments({ pageResponses: { 1: firstPage.promise } });
    renderPage();

    expect(screen.getByText('Loading Documents…')).toBeInTheDocument();
    expect(
      screen.queryByText('No Documents yet. Upload one to start.'),
    ).not.toBeInTheDocument();

    await act(async () => {
      firstPage.resolve(
        jsonResponse({ success: true, data: [], total: 0 }),
      );
    });

    expect(
      await screen.findByText('No Documents yet. Upload one to start.'),
    ).toBeInTheDocument();
    expect(screen.queryByText('Loading Documents…')).not.toBeInTheDocument();
  });

  it('clamps a page past the last page through onPageChange', async () => {
    const onPageChange = vi.fn();
    stubDocuments({ pages: { 9: [] }, total: 21 });
    renderPage({ page: 9, onPageChange });

    await waitFor(() =>
      expect(onPageChange).toHaveBeenCalledWith(2, { replace: true }),
    );
  });

  it('clamps a page past the last page when there are no Documents', async () => {
    const onPageChange = vi.fn();
    stubDocuments({ pages: { 5: [] }, total: 0 });
    renderPage({ page: 5, onPageChange });

    await waitFor(() =>
      expect(onPageChange).toHaveBeenCalledWith(1, { replace: true }),
    );
  });

  it('keeps the shown page while hidden and fetches a page opened on return', async () => {
    const { fetchMock } = stubDocuments({
      pages: {
        1: [documentRow('doc-1', { title: 'Document 1' })],
        3: [documentRow('doc-41', { title: 'Document 41' })],
      },
      total: 41,
    });
    const onPageChange = vi.fn();
    const view = renderPage({ page: 3, onPageChange });

    expect(await screen.findByText('Document 41')).toBeInTheDocument();
    expect(screen.getByText('Showing 41–41 of 41')).toBeInTheDocument();
    const pageOneRequests = () =>
      fetchMock.mock.calls.filter(
        ([url]) => String(url) === '/api/documents?page=1&page_size=20',
      );

    view.rerender(documentsPage({ page: 1, active: false, onPageChange }));
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    expect(pageOneRequests()).toHaveLength(0);
    expect(screen.getByText('Document 41')).toBeInTheDocument();

    view.rerender(documentsPage({ page: 3, active: true, onPageChange }));
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    expect(pageOneRequests()).toHaveLength(0);
    expect(screen.getByText('Document 41')).toBeInTheDocument();

    view.rerender(documentsPage({ page: 1, active: true, onPageChange }));
    expect(await screen.findByText('Document 1')).toBeInTheDocument();
    expect(screen.queryByText('Document 41')).not.toBeInTheDocument();
    expect(screen.getByText('Showing 1–20 of 41')).toBeInTheDocument();
  });

  it('keeps the old rows and disables the pager while a page loads', async () => {
    const pageTwo = deferred<Response>();
    const firstPage = Array.from({ length: 20 }, (_, index) =>
      documentRow(`doc-${index + 1}`, { title: `Document ${index + 1}` }),
    );
    const secondPage = [documentRow('doc-21', { title: 'Document 21' })];
    stubDocuments({
      pages: { 1: firstPage, 2: secondPage },
      pageResponses: { 2: pageTwo.promise },
      total: 41,
    });
    const user = userEvent.setup();
    render(<PagedDocumentsPage />);

    expect(await screen.findByText('Document 1')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Page 2' }));

    expect(screen.getByText('Document 1')).toBeInTheDocument();
    expect(screen.getByText('Showing 1–20 of 41')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Page 1' })).toHaveAttribute(
      'aria-current',
      'page',
    );
    expect(screen.getByRole('button', { name: 'Previous page' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Next page' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Page 2' })).toBeDisabled();

    await act(async () => {
      pageTwo.resolve(
        jsonResponse({ success: true, data: secondPage, total: 41 }),
      );
    });

    expect(await screen.findByText('Document 21')).toBeInTheDocument();
    expect(screen.queryByText('Document 1')).not.toBeInTheDocument();
    expect(screen.getByText('Showing 21–40 of 41')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Page 2' })).toHaveAttribute(
      'aria-current',
      'page',
    );
    expect(screen.getByRole('button', { name: 'Page 2' })).toBeEnabled();
  });

  it('retries a page whose fetch failed', async () => {
    const firstPage = Array.from({ length: 20 }, (_, index) =>
      documentRow(`doc-${index + 1}`, { title: `Document ${index + 1}` }),
    );
    const secondPage = [documentRow('doc-21', { title: 'Document 21' })];
    stubDocuments({
      pages: { 1: firstPage, 2: secondPage },
      pageFailures: { 2: 1 },
      total: 41,
    });
    const user = userEvent.setup();
    render(<PagedDocumentsPage />);

    expect(await screen.findByText('Document 1')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Page 2' }));

    expect(await screen.findByRole('alert')).toHaveTextContent('The list failed.');
    expect(screen.getByText('Document 1')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Page 1' })).toHaveAttribute(
      'aria-current',
      'page',
    );

    await user.click(screen.getByRole('button', { name: 'Page 2' }));

    expect(await screen.findByText('Document 21')).toBeInTheDocument();
    expect(screen.getByText('Showing 21–40 of 41')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Page 2' })).toHaveAttribute(
      'aria-current',
      'page',
    );
  });

  it('ignores a stale response when the page changes again before it lands', async () => {
    const pageTwo = deferred<Response>();
    const firstPage = Array.from({ length: 20 }, (_, index) =>
      documentRow(`doc-${index + 1}`, { title: `Document ${index + 1}` }),
    );
    const thirdPage = [documentRow('doc-41', { title: 'Document 41' })];
    const { fetchMock } = stubDocuments({
      pages: { 1: firstPage, 2: [], 3: thirdPage },
      pageResponses: { 2: pageTwo.promise },
      total: 61,
    });
    const user = userEvent.setup();
    render(<QuickPageChange />);

    expect(await screen.findByText('Document 1')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Page 2' }));
    await user.click(screen.getByRole('button', { name: 'Go to page 3' }));

    expect(await screen.findByText('Document 41')).toBeInTheDocument();
    expect(screen.getByText('Showing 41–60 of 61')).toBeInTheDocument();
    const pageThreeRequests = () =>
      fetchMock.mock.calls.filter(
        ([url]) => String(url) === '/api/documents?page=3&page_size=20',
      ).length;
    expect(pageThreeRequests()).toBe(1);

    await act(async () => {
      pageTwo.resolve(
        jsonResponse({
          success: true,
          data: [documentRow('doc-21', { title: 'Document 21' })],
          total: 61,
        }),
      );
    });

    expect(pageThreeRequests()).toBe(1);
    expect(screen.getByText('Document 41')).toBeInTheDocument();
    expect(screen.queryByText('Document 21')).not.toBeInTheDocument();
    expect(screen.getByText('Showing 41–60 of 61')).toBeInTheDocument();
  });

  it('opens page 1 after an upload from a later page', async () => {
    const uploadedDoc = documentRow('doc-new', {
      title: 'New Note',
      parse_status: 'pending',
    });
    const { fetchMock, stream } = stubDocuments({
      pages: { 3: [documentRow('doc-41', { title: 'Document 41' })] },
      total: 41,
      upload: uploadedDoc,
    });
    const onPageChange = vi.fn();
    const user = userEvent.setup();
    renderPage({ page: 3, onPageChange });

    await screen.findByText('Document 41');
    await user.click(screen.getByRole('button', { name: 'Upload' }));
    await uploadFromPage(user, stream, fetchMock);

    expect(onPageChange).toHaveBeenCalledWith(1);
    expect(row('doc-new')).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Done' }));
    await act(async () => {
      stream.send(ingestFrame('completed', {}, 1));
    });
  });

  it('keeps an ingest event that lands before page 1 after an upload', async () => {
    const uploadedDoc = documentRow('doc-new', {
      title: 'New Note',
      parse_status: 'pending',
    });
    const pageOne = deferred<Response>();
    const { fetchMock, stream } = stubDocuments({
      pages: { 3: [documentRow('doc-41', { title: 'Document 41' })] },
      pageResponses: { 1: pageOne.promise },
      total: 42,
      upload: uploadedDoc,
    });
    const user = userEvent.setup();
    render(<PagedDocumentsPage initialPage={3} />);

    await screen.findByText('Document 41');
    await user.click(screen.getByRole('button', { name: 'Upload' }));
    await uploadFromPage(user, stream, fetchMock);

    await act(async () => {
      stream.send(ingestFrame('completed', {}, 1));
    });
    await user.click(screen.getByRole('button', { name: 'Done' }));

    await act(async () => {
      pageOne.resolve(
        jsonResponse({ success: true, data: [uploadedDoc], total: 42 }),
      );
    });

    await waitFor(() => expect(row('doc-new')).toBeInTheDocument());
    expect(within(row('doc-new')).getByText('Completed')).toBeInTheDocument();
  });

  it('steps back a page after deleting the only row on it', async () => {
    const onPageChange = vi.fn();
    stubDocuments({
      pages: { 3: [documentRow('doc-41', { title: 'Document 41' })] },
      total: 41,
    });
    const user = userEvent.setup();
    renderPage({ page: 3, onPageChange });

    await user.click(
      await screen.findByRole('button', { name: 'Delete Document 41' }),
    );
    await user.click(screen.getByRole('button', { name: 'Delete' }));

    await waitFor(() =>
      expect(onPageChange).toHaveBeenCalledWith(2, { replace: true }),
    );
    expect(screen.queryByText('Document 41')).not.toBeInTheDocument();
  });

  it('does not let a finished reload overwrite a page opened meanwhile', async () => {
    const reload = deferred<Response>();
    stubDocuments({
      pages: {
        2: [documentRow('doc-21', { title: 'Document 21' })],
        3: [documentRow('doc-41', { title: 'Document 41' })],
      },
      reloadResponse: { page: 3, response: reload.promise },
      total: 61,
    });
    const user = userEvent.setup();
    render(<PagedDocumentsPage initialPage={3} />);

    await screen.findByText('Document 41');
    await user.click(screen.getByRole('button', { name: 'Delete Document 41' }));
    await user.click(screen.getByRole('button', { name: 'Delete' }));

    expect(await screen.findByText('Showing 41–60 of 60')).toBeInTheDocument();
    expect(screen.getByRole('navigation', { name: 'Pagination' })).toBeInTheDocument();
    expect(
      screen.queryByText('No Documents yet. Upload one to start.'),
    ).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Page 2' }));
    expect(await screen.findByText('Document 21')).toBeInTheDocument();
    expect(screen.getByText('Showing 21–40 of 60')).toBeInTheDocument();

    await act(async () => {
      reload.resolve(
        jsonResponse({
          success: true,
          data: [
            documentRow('doc-41', { title: 'Document 41' }),
            documentRow('doc-42', { title: 'Document 42' }),
          ],
          total: 41,
        }),
      );
    });

    expect(screen.getByText('Document 21')).toBeInTheDocument();
    expect(screen.queryByText('Document 42')).not.toBeInTheDocument();
    expect(screen.getByText('Showing 21–40 of 60')).toBeInTheDocument();
  });

  it('offers delete only on Documents the caller owns', async () => {
    stubDocuments({
      page: [
        documentRow('doc-1', { title: 'Tax Guide', owned: true }),
        documentRow('doc-2', { title: 'Audit Notes', owned: false }),
      ],
    });
    renderPage();

    expect(await screen.findByRole('button', { name: 'Delete Tax Guide' })).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: 'Delete Audit Notes' }),
    ).not.toBeInTheDocument();
  });

  it('asks before deleting, sends nothing on cancel, and removes the row on confirm', async () => {
    const { fetchMock } = stubDocuments({
      page: [documentRow('doc-1', { title: 'Tax Guide' })],
    });
    const user = userEvent.setup();
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'Delete Tax Guide' }));
    expect(screen.getByRole('alertdialog')).toHaveTextContent('Delete Tax Guide?');
    await user.click(screen.getByRole('button', { name: 'Cancel' }));

    expect(
      fetchMock.mock.calls.filter(([, init]) => init?.method === 'DELETE'),
    ).toHaveLength(0);
    expect(screen.getByText('Tax Guide')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Delete Tax Guide' }));
    await user.click(screen.getByRole('button', { name: 'Delete' }));

    await waitFor(() => expect(screen.queryByText('Tax Guide')).not.toBeInTheDocument());
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/documents/doc-1',
      expect.objectContaining({
        method: 'DELETE',
        headers: expect.objectContaining({ Authorization: 'Bearer secret' }),
      }),
    );
  });

  it('shows a failed delete and keeps the row', async () => {
    const { fetchMock } = stubDocuments({
      page: [documentRow('doc-1', { title: 'Tax Guide' })],
      deleteError: {
        status: 403,
        body: {
          success: false,
          error: { code: 1002, message: 'Only the owner can delete the Document' },
        },
      },
    });
    const user = userEvent.setup();
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'Delete Tax Guide' }));
    await user.click(screen.getByRole('button', { name: 'Delete' }));

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Only the owner can delete the Document',
    );
    expect(screen.getByText('Tax Guide')).toBeInTheDocument();
    expect(
      fetchMock.mock.calls.filter(([, init]) => init?.method === 'DELETE'),
    ).toHaveLength(1);
  });

  it('keeps the row removed when the refresh after a delete fails', async () => {
    stubDocuments({
      page: [documentRow('doc-1', { title: 'Tax Guide' })],
      refreshError: {
        status: 500,
        body: { success: false, error: { code: 1006, message: 'The list failed.' } },
      },
    });
    const user = userEvent.setup();
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'Delete Tax Guide' }));
    await user.click(screen.getByRole('button', { name: 'Delete' }));

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Could not refresh the list.',
    );
    expect(screen.queryByText('Tax Guide')).not.toBeInTheDocument();
    expect(screen.queryByText('The list failed.')).not.toBeInTheDocument();
  });

  it('aborts the ingest follower when its Document is deleted', async () => {
    const uploadedDoc = documentRow('doc-new', {
      title: 'New Note',
      parse_status: 'pending',
    });
    const { fetchMock, stream, eventCalls } = stubDocuments({
      page: [],
      upload: uploadedDoc,
    });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('No Documents yet. Upload one to start.');
    await user.click(screen.getByRole('button', { name: 'Upload' }));
    await uploadFromPage(user, stream, fetchMock);
    await user.click(screen.getByRole('button', { name: 'Done' }));

    await user.click(screen.getByRole('button', { name: 'Delete New Note' }));
    await user.click(screen.getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(screen.queryByText('New Note')).not.toBeInTheDocument());

    // The server closes the stream once the row is gone. A follower that was
    // not aborted reconnects and gets the not-found answer.
    try {
      stream.close();
    } catch {
      // The aborted follower already cancelled the stream.
    }
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20));
    });

    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(eventCalls()).toBe(1);
  });

  it('ignores an upload that finishes after the dialog closes but still adds the row', async () => {
    const response = deferred<Response>();
    const { fetchMock, stream } = stubDocuments({
      page: [],
      uploadResponse: response.promise,
    });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('No Documents yet. Upload one to start.');
    await user.click(screen.getByRole('button', { name: 'Upload' }));
    await user.upload(
      screen.getByLabelText('Source File'),
      new File(['hello'], 'note.md', { type: 'text/markdown' }),
    );
    await user.click(screen.getByRole('button', { name: 'Upload' }));
    await waitFor(() =>
      expect(fetchMock.mock.calls.some(([url]) => url === '/api/documents')).toBe(true),
    );

    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    response.resolve(
      jsonResponse({
        success: true,
        data: documentRow('doc-new', { title: 'New Note', parse_status: 'pending' }),
      }),
    );

    await waitFor(() => expect(row('doc-new')).toBeInTheDocument());
    await user.click(screen.getByRole('button', { name: 'Upload' }));

    expect(await screen.findByLabelText('Source File')).toBeInTheDocument();
    expect(screen.queryByText('Waiting for ingest to start…')).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    await act(async () => {
      stream.send(ingestFrame('completed', {}, 1));
    });
  });

  it('shows the ingest steps live and ends Completed', async () => {
    const uploadedDoc = documentRow('doc-new', { title: 'New Note', parse_status: 'pending' });
    const { fetchMock, stream } = stubDocuments({ page: [], upload: uploadedDoc });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('No Documents yet. Upload one to start.');
    await user.click(screen.getByRole('button', { name: 'Upload' }));
    await uploadFromPage(user, stream, fetchMock);

    await act(async () => {
      stream.send(ingestFrame('parse_started', { attempt: 1 }, 1));
    });
    expect(await screen.findByText('Parsing (attempt 1)')).toBeInTheDocument();

    await act(async () => {
      stream.send(ingestFrame('parse_finished', { chunks: 4 }, 2));
      stream.send(ingestFrame('embed_batch_finished', { from: 0, to: 3, chunks: 4 }, 3));
      stream.send(ingestFrame('completed', {}, 4));
    });

    expect(await screen.findByText('Parsed into 4 Chunks')).toBeInTheDocument();
    expect(screen.getByText('Embedded Chunks 0–3')).toBeInTheDocument();
    expect(
      within(screen.getByRole('list', { name: 'Ingest steps' })).getByText('Completed'),
    ).toBeInTheDocument();
    expect(within(row('doc-new')).getByText('Completed')).toBeInTheDocument();
  });

  it('ends a failed ingest with its reason', async () => {
    const uploadedDoc = documentRow('doc-new', { title: 'New Note', parse_status: 'pending' });
    const { fetchMock, stream } = stubDocuments({ page: [], upload: uploadedDoc });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('No Documents yet. Upload one to start.');
    await user.click(screen.getByRole('button', { name: 'Upload' }));
    await uploadFromPage(user, stream, fetchMock);

    await act(async () => {
      stream.send(ingestFrame('parse_started', { attempt: 1 }, 1));
      stream.send(ingestFrame('failed', { reason: 'The file is not readable.' }, 2));
    });

    expect(await screen.findByText('Failed: The file is not readable.')).toBeInTheDocument();
    expect(within(row('doc-new')).getByText('Failed')).toBeInTheDocument();
    expect(within(row('doc-new')).getByText('The file is not readable.')).toBeInTheDocument();
  });

  it('keeps updating the row after the upload dialog is closed', async () => {
    const uploadedDoc = documentRow('doc-new', { title: 'New Note', parse_status: 'pending' });
    const { fetchMock, stream } = stubDocuments({ page: [], upload: uploadedDoc });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('No Documents yet. Upload one to start.');
    await user.click(screen.getByRole('button', { name: 'Upload' }));
    await uploadFromPage(user, stream, fetchMock);
    await user.click(screen.getByRole('button', { name: 'Done' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());

    await act(async () => {
      stream.send(ingestFrame('parse_started', { attempt: 1 }, 1));
      stream.send(ingestFrame('completed', {}, 2));
    });

    await waitFor(() => expect(within(row('doc-new')).getByText('Completed')).toBeInTheDocument());
    expect(within(row('doc-new')).queryByText('Processing')).not.toBeInTheDocument();
  });

  it('reveals and highlights the earlier Document of a duplicate upload', async () => {
    const earlier = documentRow('doc-earlier', {
      title: 'Earlier Notes',
      file_name: 'note.md',
      owned: true,
    });
    stubDocuments({
      page: [documentRow('doc-1', { title: 'Tax Guide' })],
      duplicateOf: earlier,
    });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('Tax Guide');
    await user.click(screen.getByRole('button', { name: 'Upload' }));
    await user.upload(
      screen.getByLabelText('Source File'),
      new File(['hello'], 'note.md', { type: 'text/markdown' }),
    );
    await user.click(screen.getByRole('button', { name: 'Upload' }));

    await user.click(await screen.findByRole('button', { name: 'Earlier Notes' }));

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(row('doc-earlier')).toBeInTheDocument();
    expect(row('doc-earlier')).toHaveAttribute('data-highlighted', 'true');
  });

  it('shows a file-type icon and opens the preview sheet from the title', async () => {
    const { fetchMock } = stubDocuments({
      page: [
        documentRow('doc-1', {
          title: 'Tax Guide',
          file_name: 'tax.md',
          file_type: 'md',
        }),
        documentRow('doc-2', {
          title: 'The Report',
          file_name: 'report.pdf',
          file_type: 'pdf',
        }),
      ],
      total: 2,
    });
    const user = userEvent.setup();
    renderPage();

    const open = await screen.findByRole('button', { name: 'Open Tax Guide' });
    expect(
      row('doc-1').querySelector('[data-file-type-group="text"]'),
    ).not.toBeNull();
    expect(
      row('doc-2').querySelector('[data-file-type-group="pdf"]'),
    ).not.toBeNull();

    await user.click(open);

    const sheet = await screen.findByRole('dialog');
    expect(within(sheet).getByText('Tax Guide')).toBeInTheDocument();
    expect(within(sheet).getByText(/tax\.md/)).toBeInTheDocument();
    expect(
      await within(sheet).findByRole(
        'heading',
        { name: 'Tax rules' },
        { timeout: 3000 },
      ),
    ).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/documents/doc-1/file',
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer secret' }),
      }),
    );
  });

  it('destroys the first PDF document when another Document is opened', async () => {
    const first = {
      promise: Promise.resolve(
        pdfDocument([pdfPage({ items: ['first page'] })]),
      ),
      destroy: vi.fn(async () => {}),
    };
    const second = {
      promise: Promise.resolve(
        pdfDocument([pdfPage({ items: ['second page'] })]),
      ),
      destroy: vi.fn(async () => {}),
    };
    getDocument.mockReturnValueOnce(first).mockReturnValueOnce(second);
    stubDocuments({
      page: [
        documentRow('doc-1', {
          title: 'First PDF',
          file_name: 'first.pdf',
          file_type: 'pdf',
        }),
        documentRow('doc-2', {
          title: 'Second PDF',
          file_name: 'second.pdf',
          file_type: 'pdf',
        }),
      ],
      total: 2,
    });
    const user = userEvent.setup();
    renderPage();

    await user.click(
      await screen.findByRole('button', { name: 'Open First PDF' }),
    );
    expect(
      await screen.findByRole('document', { name: 'First PDF PDF' }),
    ).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Open Second PDF' }));

    expect(
      await screen.findByRole('document', { name: 'Second PDF PDF' }),
    ).toBeInTheDocument();
    expect(first.destroy).toHaveBeenCalled();
    expect(second.destroy).not.toHaveBeenCalled();
  });

  it('closes the preview sheet when the page goes inactive', async () => {
    stubDocuments({
      page: [documentRow('doc-1', { title: 'Tax Guide' })],
      total: 1,
    });
    const onPageChange = vi.fn();
    const user = userEvent.setup();
    const view = renderPage({ onPageChange });

    await user.click(
      await screen.findByRole('button', { name: 'Open Tax Guide' }),
    );
    expect(await screen.findByRole('dialog')).toBeInTheDocument();

    view.rerender(documentsPage({ active: false, onPageChange }));

    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument(),
    );
  });

  it('shows the error instead of the empty state when the list fails', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        { success: false, error: { code: 1006, message: 'The list failed.' } },
        500,
      ),
    );
    renderPage();

    expect(await screen.findByRole('alert')).toHaveTextContent('The list failed.');
    expect(screen.queryByText('No Documents yet. Upload one to start.')).not.toBeInTheDocument();
  });

  it('reports a 401 from the list to the app', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse({ error: 'invalid API key' }, 401));
    const onUnauthorized = vi.fn();
    renderPage({ onUnauthorized });

    await waitFor(() => expect(onUnauthorized).toHaveBeenCalledTimes(1));
  });
});
