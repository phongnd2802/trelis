import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import {
  deferred,
  jsonResponse,
  sseFrame,
  sseResponse,
  stubFetch,
  type ControlledStream,
} from '../test/http';
import type {
  DocumentRow,
  IngestEvent,
  Principal,
} from '../types';
import { DocumentsPage } from './DocumentsPage';

const principal: Principal = {
  id: 'principal-1',
  name: 'alice',
  operator: false,
  groups: [],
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
  total?: number;
  nextPage?: DocumentRow[];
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
      const total = (options.total ?? (options.page ?? []).length) - deleted.size;
      const rows = (page === 2 && options.nextPage ? options.nextPage : options.page ?? [])
        .filter((document) => !deleted.has(document.id));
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

function renderPage(onUnauthorized = vi.fn()) {
  return render(
    <DocumentsPage
      apiKey="secret"
      principal={principal}
      active
      onUnauthorized={onUnauthorized}
    />,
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

  it('loads the next page from Load more and does not repeat a row', async () => {
    const firstPage = Array.from({ length: 20 }, (_, index) =>
      documentRow(`doc-${index + 1}`, { title: `Document ${index + 1}` }),
    );
    const { fetchMock } = stubDocuments({
      page: firstPage,
      total: 21,
      nextPage: [documentRow('doc-21', { title: 'Document 21' })],
    });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('Document 1');
    await user.click(screen.getByRole('button', { name: 'Load more' }));

    expect(await screen.findByText('Document 21')).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/documents?page=2&page_size=20',
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer secret' }),
      }),
    );
    expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument();
  });

  it('does not repeat a row when an upload shifts the pages', async () => {
    const firstPage = Array.from({ length: 20 }, (_, index) =>
      documentRow(`doc-${index + 1}`, { title: `Document ${index + 1}` }),
    );
    const { fetchMock, stream } = stubDocuments({
      page: firstPage,
      total: 21,
      nextPage: [
        documentRow('doc-20', { title: 'Document 20' }),
        documentRow('doc-21', { title: 'Document 21' }),
      ],
      upload: documentRow('doc-new', { title: 'New Note', parse_status: 'pending' }),
    });
    const user = userEvent.setup();
    renderPage();

    await screen.findByText('Document 1');
    await user.click(screen.getByRole('button', { name: 'Upload' }));
    await uploadFromPage(user, stream, fetchMock);
    await user.click(screen.getByRole('button', { name: 'Done' }));
    await user.click(screen.getByRole('button', { name: 'Load more' }));

    expect(await screen.findByText('Document 21')).toBeInTheDocument();
    const ids = Array.from(document.querySelectorAll('[data-document-id]')).map((item) =>
      item.getAttribute('data-document-id'),
    );
    expect(ids).toHaveLength(new Set(ids).size);

    await act(async () => {
      stream.send(ingestFrame('completed', {}, 1));
    });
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
    renderPage(onUnauthorized);

    await waitFor(() => expect(onUnauthorized).toHaveBeenCalledTimes(1));
  });
});
