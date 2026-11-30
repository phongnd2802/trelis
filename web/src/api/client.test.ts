import { describe, expect, it, vi } from 'vitest';

import { jsonResponse, sseFrame, sseResponse, stubFetch } from '../test/http';
import type { IngestEvent } from '../types';
import {
  createConversation,
  DuplicateDocumentError,
  getConversation,
  isNotFound,
  listDocuments,
  streamAnswer,
  streamIngestEvents,
  uploadDocument,
} from './client';

const documentRow = {
  id: 'doc-1',
  title: 'Tax Guide',
  file_name: 'tax.md',
  file_type: 'md',
  file_size: 10,
  parse_status: 'completed',
  owned: true,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
};

const earlierDocument = {
  ...documentRow,
  id: 'doc-earlier',
  title: 'Earlier Notes',
  file_name: 'notes.md',
};

function ingestFrame(type: string, detail: unknown, id: number, uploadId = 'upload-1'): string {
  return sseFrame(
    type,
    {
      document_id: 'doc-1',
      upload_id: uploadId,
      type,
      detail,
      created_at: '2026-01-01T00:00:00Z',
    },
    id,
  );
}

describe('listDocuments', () => {
  it('returns the rows and the total from the page envelope', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse({
        success: true,
        data: [documentRow],
        total: 21,
        page: 2,
        page_size: 20,
      }),
    );

    const page = await listDocuments('secret', 2, 20);

    expect(page).toEqual({ documents: [documentRow], total: 21 });
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/documents?page=2&page_size=20',
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer secret' }),
      }),
    );
  });
});

describe('uploadDocument', () => {
  it('posts the file and the Access List as multipart fields', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse({ success: true, data: documentRow }));
    const file = new File(['hello'], 'tax.md', { type: 'text/markdown' });

    const uploaded = await uploadDocument('secret', file, {
      principals: ['bob'],
      groups: ['legal', 'tax'],
      everyone: true,
    });

    expect(uploaded).toEqual(documentRow);
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/documents');
    expect(init.method).toBe('POST');
    expect(init.headers).toEqual({ Authorization: 'Bearer secret' });
    const body = init.body as FormData;
    expect(body.get('file')).toBe(file);
    expect(body.get('principals')).toBe('bob');
    expect(body.get('groups')).toBe('legal,tax');
    expect(body.get('everyone')).toBe('true');
  });

  it('carries the earlier Document on a 409 duplicate error', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        {
          success: false,
          message: 'Document already exists: notes.md',
          data: earlierDocument,
          code: 'duplicate_document',
        },
        409,
      ),
    );

    const failure = uploadDocument('secret', new File(['hello'], 'notes.md'), {
      principals: [],
      groups: [],
      everyone: false,
    });

    await expect(failure).rejects.toBeInstanceOf(DuplicateDocumentError);
    await expect(failure).rejects.toMatchObject({
      status: 409,
      message: 'Document already exists: notes.md',
      document: earlierDocument,
    });
  });

  it('shows the server message of a rejected upload', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        {
          success: false,
          error: { code: 1000, message: 'Invalid access list: principal ghost not found' },
        },
        400,
      ),
    );

    await expect(
      uploadDocument('secret', new File(['hello'], 'notes.md'), {
        principals: ['ghost'],
        groups: [],
        everyone: false,
      }),
    ).rejects.toThrow('Invalid access list: principal ghost not found');
  });
});

describe('createConversation', () => {
  it('posts an empty body and returns the new Conversation', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        {
          success: true,
          data: { id: 'conversation-1', created_at: '2026-01-01T00:00:00Z' },
        },
        201,
      ),
    );

    const created = await createConversation('secret');

    expect(created).toEqual({
      id: 'conversation-1',
      created_at: '2026-01-01T00:00:00Z',
    });
    expect(fetchMock).toHaveBeenCalledWith('/api/conversations', {
      method: 'POST',
      headers: {
        Authorization: 'Bearer secret',
        'Content-Type': 'application/json',
      },
      body: '{}',
    });
  });

  it('shows the server message when creation fails', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        { success: false, error: { code: 1006, message: 'The store is unavailable.' } },
        500,
      ),
    );

    await expect(createConversation('secret')).rejects.toThrow(
      'The store is unavailable.',
    );
  });
});

describe('getConversation', () => {
  it('returns the Conversation with its turns', async () => {
    const conversation = {
      id: 'conversation-1',
      created_at: '2026-01-01T00:00:00Z',
      turns: [
        {
          seq: 1,
          question: 'What is the rate?',
          rewritten_query: 'What is the tax rate?',
          answer: 'Ten percent.',
          created_at: '2026-01-01T00:00:00Z',
        },
      ],
    };
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse({ success: true, data: conversation }));

    const read = await getConversation('secret', 'conversation-1');

    expect(read).toEqual(conversation);
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/conversations/conversation-1',
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer secret' }),
      }),
    );
  });

  it('reports an unknown Conversation as a 404', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        { success: false, error: { code: 1004, message: 'conversation not found' } },
        404,
      ),
    );

    const failure = await getConversation('secret', 'missing').catch(
      (error: unknown) => error,
    );

    expect(isNotFound(failure)).toBe(true);
    expect(failure).toMatchObject({ message: 'conversation not found' });
  });
});

describe('streamAnswer', () => {
  function closeAndWait(stream: ReturnType<typeof sseResponse>, done: Promise<void>) {
    stream.close();
    return done;
  }

  it('sends the Conversation and Retrieval Config when given', async () => {
    const fetchMock = stubFetch();
    const stream = sseResponse();
    fetchMock.mockResolvedValue(stream.response);

    await closeAndWait(
      stream,
      streamAnswer('And in 2024?', 'secret', {}, {
        conversationId: 'conversation-1',
        retrievalConfig: { techniques: ['dense', 'query_rewrite'] },
      }),
    );

    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(JSON.parse(String(init.body))).toEqual({
      query: 'And in 2024?',
      debug: false,
      conversation_id: 'conversation-1',
      retrieval_config: { techniques: ['dense', 'query_rewrite'] },
    });
  });

  });

describe('streamIngestEvents', () => {
  it('dispatches every event type and stops at the terminal event', async () => {
    const fetchMock = stubFetch();
    const stream = sseResponse();
    fetchMock.mockResolvedValue(stream.response);
    const events: IngestEvent[] = [];

    const done = streamIngestEvents('secret', 'doc-1', (event) => events.push(event));
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));

    stream.send(ingestFrame('parse_started', { attempt: 1 }, 1));
    stream.send(ingestFrame('parse_finished', { chunks: 4 }, 2));
    stream.send(ingestFrame('embed_batch_finished', { from: 0, to: 3, chunks: 4 }, 3));
    stream.send(ingestFrame('completed', {}, 4));
    stream.send(ingestFrame('failed', { reason: 'too late' }, 5));
    stream.close();

    await done;

    expect(events.map((event) => event.type)).toEqual([
      'parse_started',
      'parse_finished',
      'embed_batch_finished',
      'completed',
    ]);
    expect(events[0].detail).toEqual({ attempt: 1 });
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it('waits before reconnecting, doubles the wait, and resets after an event', async () => {
    vi.useFakeTimers();
    try {
      const fetchMock = stubFetch();
      const first = sseResponse();
      const second = sseResponse();
      const third = sseResponse();
      const fourth = sseResponse();
      fetchMock
        .mockResolvedValueOnce(first.response)
        .mockResolvedValueOnce(second.response)
        .mockResolvedValueOnce(third.response)
        .mockResolvedValueOnce(fourth.response);
      const events: IngestEvent[] = [];

      const done = streamIngestEvents('secret', 'doc-1', (event) => events.push(event));
      await vi.advanceTimersByTimeAsync(0);
      expect(fetchMock).toHaveBeenCalledTimes(1);

      first.send(ingestFrame('parse_started', { attempt: 1 }, 7));
      first.close();
      await vi.advanceTimersByTimeAsync(0);
      await vi.advanceTimersByTimeAsync(999);
      expect(fetchMock).toHaveBeenCalledTimes(1);
      await vi.advanceTimersByTimeAsync(1);
      expect(fetchMock).toHaveBeenCalledTimes(2);

      second.close();
      await vi.advanceTimersByTimeAsync(0);
      await vi.advanceTimersByTimeAsync(1999);
      expect(fetchMock).toHaveBeenCalledTimes(2);
      await vi.advanceTimersByTimeAsync(1);
      expect(fetchMock).toHaveBeenCalledTimes(3);

      third.send(ingestFrame('parse_finished', { chunks: 4 }, 8));
      third.close();
      await vi.advanceTimersByTimeAsync(0);
      await vi.advanceTimersByTimeAsync(999);
      expect(fetchMock).toHaveBeenCalledTimes(3);
      await vi.advanceTimersByTimeAsync(1);
      expect(fetchMock).toHaveBeenCalledTimes(4);

      const [, init] = fetchMock.mock.calls[1] as [string, RequestInit];
      expect(init.headers).toMatchObject({ 'Last-Event-ID': '7' });

      fourth.send(ingestFrame('completed', {}, 9));
      fourth.close();
      await done;

      expect(events.map((event) => event.type)).toEqual([
        'parse_started',
        'parse_finished',
        'completed',
      ]);
      expect(fetchMock).toHaveBeenCalledWith(
        '/api/documents/doc-1/events',
        expect.objectContaining({
          headers: expect.objectContaining({
            Authorization: 'Bearer secret',
            Accept: 'text/event-stream',
            'Last-Event-ID': '7',
          }),
        }),
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it('stops waiting as soon as its signal aborts', async () => {
    vi.useFakeTimers();
    try {
      const fetchMock = stubFetch();
      const first = sseResponse();
      fetchMock.mockResolvedValueOnce(first.response);
      const controller = new AbortController();

      const done = streamIngestEvents('secret', 'doc-1', () => {}, controller.signal);
      await vi.advanceTimersByTimeAsync(0);
      first.close();
      await vi.advanceTimersByTimeAsync(0);

      controller.abort();
      await done;
      expect(fetchMock).toHaveBeenCalledTimes(1);

      await vi.advanceTimersByTimeAsync(5000);
      expect(fetchMock).toHaveBeenCalledTimes(1);
    } finally {
      vi.useRealTimers();
    }
  });
});
