import { describe, expect, it, vi } from 'vitest';

import {
  blobResponse,
  jsonResponse,
  sseFrame,
  sseResponse,
  stubFetch,
  textResponse,
} from '../test/http';
import type { IngestEvent, ProgressEvent } from '../types';
import {
  ApiError,
  connectMcpServer,
  createConversation,
  createMcpServer,
  deleteMcpServer,
  describeInlineError,
  DuplicateDocumentError,
  getConversation,
  getDocumentFile,
  getDocumentLayout,
  getDocumentMarkdown,
  isLayoutNotStored,
  isMarkdownNotStored,
  isNotFound,
  listDocuments,
  listMcpServers,
  resolveToolApproval,
  streamAnswer,
  streamIngestEvents,
  testMcpServer,
  updateMcpServer,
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

describe('getDocumentFile', () => {
  it('returns the Source File bytes fetched with the Bearer key', async () => {
    const fetchMock = stubFetch();
    const file = new Blob(['# Tax Guide'], { type: 'text/markdown' });
    fetchMock.mockResolvedValue(blobResponse(file));

    const returned = await getDocumentFile('secret', 'doc-1');

    expect(returned).toBe(file);
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/documents/doc-1/file',
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer secret' }),
      }),
    );
  });

  it('throws the API error when the Source File cannot be read', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        { success: false, error: { code: 1003, message: 'Document not found' } },
        404,
      ),
    );

    await expect(getDocumentFile('secret', 'doc-1')).rejects.toThrow(
      'Document not found',
    );
  });
});

describe('getDocumentMarkdown', () => {
  it('returns the stored Markdown fetched with the Bearer key', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      textResponse('# Tax rules\n\nPay on time.'),
    );

    const markdown = await getDocumentMarkdown('secret', 'doc-1');

    expect(markdown).toBe('# Tax rules\n\nPay on time.');
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/documents/doc-1/markdown',
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer secret' }),
      }),
    );
  });

  it('recognises the 404 for a Document with no stored Markdown', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        { success: false, error: { code: 1003, message: 'markdown not stored' } },
        404,
      ),
    );

    const error = await getDocumentMarkdown('secret', 'doc-1').catch(
      (failure: unknown) => failure,
    );

    expect(error).toBeInstanceOf(ApiError);
    expect(isMarkdownNotStored(error)).toBe(true);
  });

  it('does not mistake another 404 for a missing parsed text', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        { success: false, error: { code: 1003, message: 'Document not found' } },
        404,
      ),
    );

    const error = await getDocumentMarkdown('secret', 'doc-1').catch(
      (failure: unknown) => failure,
    );

    expect(isMarkdownNotStored(error)).toBe(false);
  });
});

describe('getDocumentLayout', () => {
  const layout = [
    {
      start: 0,
      end: 5,
      page: 1,
      bbox: { l: 0, t: 0, r: 10, b: 10, coord_origin: 'TOPLEFT' },
    },
  ];

  it('returns the stored layout fetched with the Bearer key', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse(layout));

    await expect(getDocumentLayout('secret', 'doc-1')).resolves.toEqual(layout);
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/documents/doc-1/layout',
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer secret' }),
      }),
    );
  });

  it('treats the 404 for a Document with no stored layout as no layout', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        { success: false, error: { code: 1003, message: 'layout not stored' } },
        404,
      ),
    );

    await expect(getDocumentLayout('secret', 'doc-1')).resolves.toBeNull();
  });

  it('does not mistake another 404 for a missing layout', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        { success: false, error: { code: 1003, message: 'Document not found' } },
        404,
      ),
    );

    await expect(getDocumentLayout('secret', 'doc-1')).rejects.toThrow(
      'Document not found',
    );
  });

  it('recognises only the 404 for a Document with no stored layout', () => {
    expect(isLayoutNotStored(new ApiError('layout not stored', 404))).toBe(
      true,
    );
    expect(isLayoutNotStored(new ApiError('Document not found', 404))).toBe(
      false,
    );
    expect(isLayoutNotStored(new ApiError('layout not stored', 500))).toBe(
      false,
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

  it('asks for an Agent Answer without a Retrieval Config', async () => {
    const fetchMock = stubFetch();
    const stream = sseResponse();
    fetchMock.mockResolvedValue(stream.response);

    await closeAndWait(
      stream,
      streamAnswer('What changed?', 'secret', {}, {
        conversationId: 'conversation-1',
        mode: 'agent',
      }),
    );

    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(JSON.parse(String(init.body))).toEqual({
      query: 'What changed?',
      debug: false,
      conversation_id: 'conversation-1',
      mode: 'agent',
    });
  });

  it('sends only the Retrieval Config for a Pipeline Answer request', async () => {
    const fetchMock = stubFetch();
    const stream = sseResponse();
    fetchMock.mockResolvedValue(stream.response);

    await closeAndWait(
      stream,
      streamAnswer('And in 2024?', 'secret', {}, {
        conversationId: 'conversation-1',
        retrievalConfig: { techniques: ['dense', 'query_rewrite'] },
        mode: 'pipeline',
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

  it('skips a Tool Approval whose expiry is not a date', async () => {
    const fetchMock = stubFetch();
    const stream = sseResponse();
    fetchMock.mockResolvedValue(stream.response);
    const approvals: unknown[] = [];

    const done = streamAnswer(
      'What changed?',
      'secret',
      { onToolApproval: (approval) => approvals.push(approval) },
      { mode: 'agent' },
    );
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));

    stream.send(
      sseFrame(
        'tool_approval',
        {
          approval_id: 'approval-1',
          step: 1,
          call_id: 'call-1',
          tool: 'docs__search',
          arguments: { query: 'rate' },
          expires_at: 'not-a-date',
        },
        2,
      ),
    );
    stream.close();
    await done;

    expect(approvals).toEqual([]);
  });

  it('parses a progress Answer Event with its step, status and detail', async () => {
    const fetchMock = stubFetch();
    const stream = sseResponse();
    fetchMock.mockResolvedValue(stream.response);
    const events: ProgressEvent[] = [];
    const tokens: string[] = [];

    const done = streamAnswer('What changed?', 'secret', {
      onProgress: (event) => events.push(event),
      onToken: (text) => tokens.push(text),
    });
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));

    stream.send(
      sseFrame(
        'progress',
        { step: 'search', status: 'started', detail: { technique: 'bm25' } },
        2,
      ),
    );
    stream.send(
      sseFrame(
        'progress',
        { step: 'search', status: 'finished', detail: { sources: 3 } },
        3,
      ),
    );
    stream.send(
      sseFrame(
        'progress',
        { step: 'generate', status: 'failed', detail: 'not-an-object' },
        4,
      ),
    );
    stream.send(sseFrame('token', { text: 'Alpha' }, 5));
    stream.send(sseFrame('done', { answer: 'Alpha', finish_reason: 'stop' }, 6));
    await done;

    expect(events).toEqual([
      { step: 'search', status: 'started', detail: { technique: 'bm25' } },
      { step: 'search', status: 'finished', detail: { sources: 3 } },
      { step: 'generate', status: 'failed', detail: undefined },
    ]);
    expect(tokens).toEqual(['Alpha']);
  });

  it('drops a malformed progress Answer Event', async () => {
    const fetchMock = stubFetch();
    const stream = sseResponse();
    fetchMock.mockResolvedValue(stream.response);
    const events: ProgressEvent[] = [];

    const done = streamAnswer('What changed?', 'secret', {
      onProgress: (event) => events.push(event),
    });
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));

    stream.send(sseFrame('progress', { status: 'started' }, 2));
    stream.send(sseFrame('progress', { step: 'search', status: 'done' }, 3));
    stream.send(sseFrame('progress', { step: 4, status: 'started' }, 4));
    stream.send(sseFrame('done', { answer: '', finish_reason: 'stop' }, 5));
    await done;

    expect(events).toEqual([]);
  });

  it('dispatches each tool event with its parsed fields', async () => {
    const fetchMock = stubFetch();
    const stream = sseResponse();
    fetchMock.mockResolvedValue(stream.response);
    const events: Array<[string, unknown]> = [];

    const done = streamAnswer(
      'What changed?',
      'secret',
      {
        onToolCall: (call) => events.push(['call', call]),
        onToolApproval: (approval) => events.push(['approval', approval]),
        onToolApprovalResolved: (resolved) => events.push(['resolved', resolved]),
        onToolResult: (result) => events.push(['result', result]),
      },
      { conversationId: 'conversation-1', mode: 'agent' },
    );
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));

    stream.send(
      sseFrame(
        'tool_call',
        {
          step: 1,
          call_id: 'call-1',
          tool: 'chunk_search',
          arguments: { query: 'what changed?' },
        },
        2,
      ),
    );
    stream.send(
      sseFrame(
        'tool_approval',
        {
          approval_id: 'approval-1',
          step: 1,
          call_id: 'call-1',
          tool: 'docs__search',
          arguments: { query: 'rate' },
          expires_at: '2026-01-01T00:02:00Z',
        },
        3,
      ),
    );
    stream.send(
      sseFrame(
        'tool_approval_resolved',
        { approval_id: 'approval-1', call_id: 'call-1', status: 'approved' },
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
          sources: [{ marker: 2, chunk_id: 'chunk-2', document_id: 'doc-2' }],
        },
        5,
      ),
    );
    stream.close();
    await done;

    expect(events).toEqual([
      [
        'call',
        {
          step: 1,
          call_id: 'call-1',
          tool: 'chunk_search',
          arguments: { query: 'what changed?' },
        },
      ],
      [
        'approval',
        {
          approval_id: 'approval-1',
          step: 1,
          call_id: 'call-1',
          tool: 'docs__search',
          arguments: { query: 'rate' },
          expires_at: '2026-01-01T00:02:00Z',
        },
      ],
      ['resolved', { approval_id: 'approval-1', call_id: 'call-1', status: 'approved' }],
      [
        'result',
        {
          step: 1,
          call_id: 'call-1',
          tool: 'chunk_search',
          sources: [{ marker: 2, chunk_id: 'chunk-2', document_id: 'doc-2' }],
          error: undefined,
        },
      ],
    ]);
  });

  it('skips malformed tool payloads and bad source entries', async () => {
    const fetchMock = stubFetch();
    const stream = sseResponse();
    fetchMock.mockResolvedValue(stream.response);
    const calls: unknown[] = [];
    const results: unknown[] = [];

    const done = streamAnswer(
      'What changed?',
      'secret',
      {
        onToolCall: (call) => calls.push(call),
        onToolApproval: (approval) => calls.push(approval),
        onToolApprovalResolved: (resolved) => calls.push(resolved),
        onToolResult: (result) => results.push(result),
      },
      { mode: 'agent' },
    );
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));

    stream.send(sseFrame('tool_call', { step: 1, call_id: 'call-1' }, 2));
    stream.send(
      sseFrame('tool_call', { step: 1, call_id: 'call-2', tool: 'chunk_search' }, 2),
    );
    stream.send(
      sseFrame('tool_approval', { approval_id: 'approval-1', expires_at: 3 }, 3),
    );
    stream.send(
      sseFrame(
        'tool_approval_resolved',
        { approval_id: 'approval-1', call_id: 'call-1', status: 'pending' },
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
          sources: [
            { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' },
            { marker: 'two', chunk_id: 'chunk-2', document_id: 'doc-2' },
          ],
        },
        5,
      ),
    );
    stream.close();
    await done;

    expect(calls).toEqual([]);
    expect(results).toEqual([
      {
        step: 1,
        call_id: 'call-1',
        tool: 'chunk_search',
        sources: [{ marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' }],
        error: undefined,
      },
    ]);
  });
});

describe('resolveToolApproval', () => {
  const approval = {
    id: 'approval-1',
    answer_id: 'answer-1',
    conversation_id: 'conversation-1',
    call_id: 'call-1',
    tool: 'docs__search',
    arguments: { query: 'rate' },
    status: 'approved',
    remember: false,
    created_at: '2026-01-01T00:00:00Z',
    expires_at: '2026-01-01T00:02:00Z',
    resolved_at: '2026-01-01T00:00:10Z',
  };

  it('posts the decision and returns the resolved approval', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse({ success: true, data: approval }));

    const resolved = await resolveToolApproval(
      'secret',
      'approval-1',
      'approve',
      false,
    );

    expect(resolved).toEqual(approval);
    expect(fetchMock).toHaveBeenCalledWith('/api/tool-approvals/approval-1', {
      method: 'POST',
      headers: {
        Authorization: 'Bearer secret',
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({ decision: 'approve', remember: false }),
    });
  });

  it('reports an approval that is no longer pending as a 409', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        {
          success: false,
          error: { code: 1009, message: 'tool approval is no longer pending' },
        },
        409,
      ),
    );

    const failure = await resolveToolApproval(
      'secret',
      'approval-1',
      'reject',
      false,
    ).catch((error: unknown) => error);

    expect(failure).toBeInstanceOf(ApiError);
    expect(failure).toMatchObject({
      status: 409,
      message: 'tool approval is no longer pending',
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

const mcpServer = {
  name: 'docs',
  source: 'api',
  transport: 'http',
  url: 'https://mcp.example.com/mcp',
  timeout: '30s',
  tools: ['search'],
  status: 'connected',
  missing_tools: [],
  last_error: null,
  auth: {
    kind: 'none',
    header_value_set: false,
    client_secret_set: false,
    oauth_connected: false,
  },
};

describe('listMcpServers', () => {
  it('gets every server from the data envelope', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse({ success: true, data: [mcpServer] }));

    const servers = await listMcpServers('secret');

    expect(servers).toEqual([mcpServer]);
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/mcp-servers',
      expect.objectContaining({
        headers: { Authorization: 'Bearer secret' },
      }),
    );
  });
});

describe('createMcpServer', () => {
  it('posts the server and its write-only secret', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse({ success: true, data: mcpServer }, 201));
    const body = {
      name: 'docs',
      url: 'https://mcp.example.com/mcp',
      tools: ['search'],
      timeout: '30s',
      auth: {
        kind: 'header' as const,
        header_name: 'X-API-Key',
        header_value: 'hunter2',
      },
    };

    const created = await createMcpServer('secret', body);

    expect(created).toEqual(mcpServer);
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/mcp-servers');
    expect(init.method).toBe('POST');
    expect(init.headers).toEqual({
      Authorization: 'Bearer secret',
      'Content-Type': 'application/json',
    });
    expect(JSON.parse(String(init.body))).toEqual(body);
  });

  it('shows the API message of a rejected create', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        {
          success: false,
          error: { code: 1003, message: 'MCP server "docs" already exists' },
        },
        409,
      ),
    );

    await expect(
      createMcpServer('secret', {
        name: 'docs',
        url: 'https://mcp.example.com/mcp',
        tools: ['search'],
      }),
    ).rejects.toMatchObject({
      status: 409,
      message: 'MCP server "docs" already exists',
    });
  });

  it('reports a 401 as an UnauthorizedError', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse({ error: 'invalid API key' }, 401),
    );

    await expect(listMcpServers('secret')).rejects.toMatchObject({
      name: 'UnauthorizedError',
      status: 401,
    });
  });
});

describe('updateMcpServer', () => {
  it('puts the body to the encoded name and keeps an untouched secret off the wire', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse({ success: true, data: mcpServer }));

    await updateMcpServer('secret', 'docs v2', {
      url: 'https://mcp.example.com/mcp',
      tools: ['search'],
      timeout: '30s',
      auth: { kind: 'header', header_name: 'X-API-Key' },
    });

    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/mcp-servers/docs%20v2');
    expect(init.method).toBe('PUT');
    const body = JSON.parse(String(init.body));
    expect(body.auth).toEqual({ kind: 'header', header_name: 'X-API-Key' });
    expect(body.auth).not.toHaveProperty('header_value');
  });
});

describe('deleteMcpServer', () => {
  it('deletes the named server', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse(null, 204));

    await deleteMcpServer('secret', 'docs');

    expect(fetchMock).toHaveBeenCalledWith(
      '/api/mcp-servers/docs',
      expect.objectContaining({
        method: 'DELETE',
        headers: { Authorization: 'Bearer secret' },
      }),
    );
  });
});

describe('testMcpServer', () => {
  it('posts the endpoint and returns the offered tools', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse({
        success: true,
        data: { tools: [{ name: 'search', description: 'Search docs' }] },
      }),
    );

    const result = await testMcpServer('secret', {
      url: 'https://mcp.example.com/mcp',
      timeout: '5s',
      auth: {
        kind: 'header',
        header_name: 'X-API-Key',
        header_value: 'hunter2',
      },
    });

    expect(result.tools).toEqual([{ name: 'search', description: 'Search docs' }]);
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/mcp-servers/test');
    expect(init.method).toBe('POST');
  });

  it('shows the classified cause of an unreachable server', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        {
          success: false,
          error: {
            code: 1011,
            message: 'MCP server could not be reached: unauthorized',
          },
        },
        502,
      ),
    );

    await expect(
      testMcpServer('secret', { url: 'https://mcp.example.com/mcp' }),
    ).rejects.toMatchObject({
      status: 502,
      message: 'MCP server could not be reached: unauthorized',
    });
  });
});

describe('connectMcpServer', () => {
  it('starts the flow and returns the authorization URL', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse({
        success: true,
        data: { authorization_url: 'https://auth.example.com/authorize?state=s' },
      }),
    );

    const result = await connectMcpServer('secret', 'docs');

    expect(result.authorization_url).toBe(
      'https://auth.example.com/authorize?state=s',
    );
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/mcp-servers/docs/oauth/connect');
    expect(init.method).toBe('POST');
    expect(JSON.parse(String(init.body))).toEqual({});
  });
});

describe('describeInlineError', () => {
  it('shows the API message for 400, 409 and 502', () => {
    for (const status of [400, 409, 502]) {
      expect(describeInlineError(new ApiError(`message ${status}`, status))).toBe(
        `message ${status}`,
      );
    }
  });

  it('shows a generic message for anything else', () => {
    expect(describeInlineError(new ApiError('internal detail', 500))).toBe(
      'Something went wrong. Please try again.',
    );
    expect(describeInlineError(new Error('network'))).toBe(
      'Something went wrong. Please try again.',
    );
  });
});
