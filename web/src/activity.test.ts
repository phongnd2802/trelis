import { describe, expect, it } from 'vitest';

import {
  activitySummary,
  applyProgress,
  applyToolApproval,
  applyToolApprovalResolved,
  applyToolCall,
  applyToolResult,
  currentLabel,
  endActivity,
  formatDuration,
  rowDetail,
  rowLabel,
  rowStatus,
  type ActivityRow,
  type ProgressRow,
  type ToolRow,
} from './activity';
import type {
  ProgressEvent,
  ToolApprovalEvent,
  ToolCallEvent,
  ToolResultEvent,
} from './types';

function started(
  step: string,
  detail?: Record<string, unknown>,
): ProgressEvent {
  return { step, status: 'started', detail };
}

function finished(
  step: string,
  detail?: Record<string, unknown>,
): ProgressEvent {
  return { step, status: 'finished', detail };
}

function failed(
  step: string,
  detail?: Record<string, unknown>,
): ProgressEvent {
  return { step, status: 'failed', detail };
}

function toolCall(
  step = 1,
  callId = 'call-1',
  tool = 'chunk_search',
): ToolCallEvent {
  return { step, call_id: callId, tool, arguments: { query: 'rate' } };
}

function toolResult(
  sources: ToolResultEvent['sources'] = [],
  error?: string,
): ToolResultEvent {
  return {
    step: 1,
    call_id: 'call-1',
    tool: 'chunk_search',
    sources,
    ...(error === undefined ? {} : { error }),
  };
}

const source = (marker: number, chunkId: string) => ({
  marker,
  chunk_id: chunkId,
  document_id: 'doc-1',
});

function progressRow(overrides: Partial<ProgressRow> = {}): ProgressRow {
  return {
    kind: 'progress',
    step: 'search',
    status: 'done',
    detail: { technique: 'dense', sources: 2 },
    startedAt: 0,
    endedAt: 10,
    ...overrides,
  };
}

function toolRow(overrides: Partial<ToolRow> = {}): ToolRow {
  return {
    kind: 'tool',
    step: {
      step: 1,
      callId: 'call-1',
      tool: 'chunk_search',
      arguments: {},
      status: 'done',
      sources: [],
    },
    startedAt: 0,
    endedAt: 10,
    ...overrides,
  };
}

describe('applyProgress', () => {
  it('starts a top-level row with its start time', () => {
    const rows = applyProgress(
      [],
      started('search', { technique: 'dense' }),
      1000,
    );

    expect(rows).toEqual([
      {
        kind: 'progress',
        step: 'search',
        status: 'running',
        detail: { technique: 'dense' },
        startedAt: 1000,
      },
    ]);
  });

  it('finishes a running row with its detail and end time', () => {
    let rows = applyProgress([], started('rewrite_query'), 1000);
    rows = applyProgress(
      rows,
      finished('rewrite_query', { query: 'What is the rate?' }),
      4200,
    );

    expect(rows[0]).toMatchObject({
      status: 'done',
      detail: { query: 'What is the rate?' },
      startedAt: 1000,
      endedAt: 4200,
    });
  });

  it('fails a row and keeps the identifying detail', () => {
    let rows = applyProgress(
      [],
      started('search', { technique: 'bm25', sources: 4 }),
      100,
    );
    rows = applyProgress(rows, failed('search', { technique: 'bm25' }), 900);

    expect(rows[0]).toMatchObject({
      status: 'error',
      detail: { technique: 'bm25' },
      endedAt: 900,
    });
  });

  it('finishes the latest unfinished search with the same technique', () => {
    let rows = applyProgress(
      [],
      started('search', { technique: 'dense' }),
      10,
    );
    rows = applyProgress(rows, started('search', { technique: 'dense' }), 20);
    rows = applyProgress(
      rows,
      finished('search', { technique: 'dense', sources: 3 }),
      30,
    );

    expect((rows[0] as ProgressRow).status).toBe('running');
    expect((rows[1] as ProgressRow).status).toBe('done');
    expect((rows[1] as ProgressRow).detail).toEqual({
      technique: 'dense',
      sources: 3,
    });

    rows = applyProgress(
      rows,
      finished('search', { technique: 'dense', sources: 4 }),
      40,
    );

    expect((rows[0] as ProgressRow).status).toBe('done');
  });

  it('leaves the rows alone when no running row matches', () => {
    const rows = applyProgress(
      [],
      started('search', { technique: 'dense' }),
      10,
    );

    expect(
      applyProgress(
        rows,
        finished('search', { technique: 'bm25', sources: 2 }),
        20,
      ),
    ).toBe(rows);
    expect(
      applyProgress(rows, failed('search', { technique: 'bm25' }), 30),
    ).toBe(rows);
  });

  it('nests a search under the running tool row', () => {
    let rows = applyToolCall([], toolCall(), 1000);
    rows = applyProgress(
      rows,
      started('search', { technique: 'dense' }),
      1100,
    );
    rows = applyProgress(
      rows,
      finished('search', { technique: 'dense', sources: 2 }),
      1300,
    );

    expect(rows).toHaveLength(1);
    const tool = rows[0] as ToolRow;
    expect(tool.children).toEqual([
      {
        kind: 'progress',
        step: 'search',
        status: 'done',
        detail: { technique: 'dense', sources: 2 },
        startedAt: 1100,
        endedAt: 1300,
      },
    ]);
  });

  it('keeps think rows top-level between tool rows', () => {
    let rows = applyToolCall([], toolCall(1, 'call-1'), 1);
    rows = applyProgress(rows, started('think', { step: 1 }), 2);
    rows = applyProgress(rows, finished('think', { step: 1 }), 3);
    rows = applyToolResult(rows, toolResult([]), 4);
    rows = applyToolCall(rows, toolCall(2, 'call-2', 'document_read'), 5);

    expect(rows.map((row) => row.kind)).toEqual(['tool', 'progress', 'tool']);
    expect((rows[1] as ProgressRow).step).toBe('think');
  });
});

describe('applyToolCall', () => {
  it('adds a running tool row with its start time', () => {
    const rows = applyToolCall([], toolCall(), 1500);

    expect(rows).toEqual([
      {
        kind: 'tool',
        step: {
          step: 1,
          callId: 'call-1',
          tool: 'chunk_search',
          arguments: { query: 'rate' },
          status: 'running',
          sources: [],
        },
        startedAt: 1500,
      },
    ]);
  });
});

describe('applyToolApproval', () => {
  const approval = (
    expiresAt: string,
    callId = 'call-1',
  ): ToolApprovalEvent => ({
    approval_id: 'approval-1',
    step: 1,
    call_id: callId,
    tool: 'docs__search',
    arguments: { query: 'rate' },
    expires_at: expiresAt,
  });

  it('attaches a timed pending approval to the running call', () => {
    let rows = applyToolCall([], toolCall(), 0);
    rows = applyToolApproval(
      rows,
      approval('2026-01-01T00:02:00Z'),
      Date.parse('2026-01-01T00:00:00Z'),
    );

    expect((rows[0] as ToolRow).step.approval).toEqual({
      kind: 'pending',
      id: 'approval-1',
      expiresAt: '2026-01-01T00:02:00Z',
      timed: true,
    });
  });

  it('marks an approval whose expiry has passed as untimed', () => {
    let rows = applyToolCall([], toolCall(), 0);
    rows = applyToolApproval(
      rows,
      approval('2026-01-01T00:00:00Z'),
      Date.parse('2026-01-01T00:00:01Z'),
    );

    expect((rows[0] as ToolRow).step.approval).toMatchObject({
      kind: 'pending',
      timed: false,
    });
  });

  it('leaves the rows alone for an unknown call id', () => {
    const rows = applyToolCall([], toolCall(), 0);

    expect(
      applyToolApproval(
        rows,
        approval('2026-01-01T00:02:00Z', 'call-2'),
        1,
      ),
    ).toBe(rows);
  });
});

describe('applyToolApprovalResolved', () => {
  it('settles the approval the event names', () => {
    let rows = applyToolCall([], toolCall(), 0);
    rows = applyToolApproval(
      rows,
      {
        approval_id: 'approval-1',
        step: 1,
        call_id: 'call-1',
        tool: 'docs__search',
        arguments: {},
        expires_at: '2026-01-01T00:02:00Z',
      },
      0,
    );
    rows = applyToolApprovalResolved(rows, {
      approval_id: 'approval-1',
      call_id: 'call-1',
      status: 'rejected',
    });

    expect((rows[0] as ToolRow).step.approval).toEqual({
      kind: 'settled',
      id: 'approval-1',
      status: 'rejected',
    });
  });
});

describe('applyToolResult', () => {
  it('finishes the latest running call with its sources', () => {
    let rows = applyToolCall([], toolCall(1, 'call_0'), 10);
    rows = applyToolResult(
      rows,
      {
        step: 1,
        call_id: 'call_0',
        tool: 'chunk_search',
        sources: [source(1, 'chunk-1')],
      },
      30,
    );

    expect(rows[0]).toMatchObject({
      endedAt: 30,
      step: { status: 'done', sources: [source(1, 'chunk-1')] },
    });
  });

  it('marks a failed call with its error', () => {
    let rows = applyToolCall([], toolCall(), 10);
    rows = applyToolResult(rows, toolResult([], 'document not found'), 30);

    expect(rows[0]).toMatchObject({
      endedAt: 30,
      step: { status: 'error', error: 'document not found' },
    });
  });

  it('ignores a result when no matching call is running', () => {
    const rows = applyToolCall([], toolCall(), 10);
    const ended = applyToolResult(rows, toolResult([]), 20);
    const again = applyToolResult(ended, toolResult([source(1, 'chunk-1')]), 30);

    expect(again[0]).toMatchObject({
      endedAt: 20,
      step: { sources: [] },
    });
  });
});

describe('endActivity', () => {
  it('ends running rows and an open approval on done', () => {
    let rows = applyProgress([], started('compact_history'), 0);
    rows = applyToolCall(rows, toolCall(), 1);
    rows = applyToolApproval(
      rows,
      {
        approval_id: 'approval-1',
        step: 1,
        call_id: 'call-1',
        tool: 'docs__search',
        arguments: {},
        expires_at: '2026-01-01T00:02:00Z',
      },
      2,
    );
    rows = applyProgress(rows, started('search', { technique: 'dense' }), 3);
    rows = endActivity(rows, 50, 'done');

    expect((rows[0] as ProgressRow).status).toBe('ended');
    expect((rows[0] as ProgressRow).endedAt).toBe(50);
    expect(rows[1]).toMatchObject({
      endedAt: 50,
      step: {
        status: 'ended',
        approval: { kind: 'ended', reason: 'answer-ended' },
      },
    });
    expect((rows[1] as ToolRow).children?.[0].status).toBe('ended');
    expect((rows[1] as ToolRow).children?.[0].endedAt).toBe(50);
  });

  it('uses the stopped reason when the answer is stopped', () => {
    let rows = applyToolCall([], toolCall(), 0);
    rows = applyToolApproval(
      rows,
      {
        approval_id: 'approval-1',
        step: 1,
        call_id: 'call-1',
        tool: 'docs__search',
        arguments: {},
        expires_at: '2026-01-01T00:02:00Z',
      },
      1,
    );
    rows = endActivity(rows, 50, 'stopped');

    expect(rows[0]).toMatchObject({
      endedAt: 50,
      step: {
        status: 'ended',
        approval: { kind: 'ended', reason: 'stopped' },
      },
    });
  });

  it('marks running rows failed when the answer fails', () => {
    let rows = applyProgress([], started('generate'), 10);
    rows = applyToolCall(rows, toolCall(), 11);
    rows = endActivity(rows, 50, 'error');

    expect((rows[0] as ProgressRow).status).toBe('error');
    expect((rows[1] as ToolRow).step.status).toBe('error');
  });

  it('ends a tool row child that is still running', () => {
    let rows = applyToolCall([], toolCall(), 0);
    rows = applyProgress(rows, started('search', { technique: 'dense' }), 10);
    rows = endActivity(rows, 50, 'done');

    expect((rows[0] as ToolRow).children?.[0].status).toBe('ended');
    expect((rows[0] as ToolRow).children?.[0].endedAt).toBe(50);
  });
});

describe('formatDuration', () => {
  it('shows milliseconds under one second', () => {
    expect(formatDuration(320)).toBe('320 ms');
  });

  it('shows tenths of a second otherwise', () => {
    expect(formatDuration(4200)).toBe('4.2s');
    expect(formatDuration(1000)).toBe('1.0s');
  });
});

describe('rowStatus', () => {
  it('reads a tool row from its step and a progress row from its status', () => {
    expect(rowStatus(progressRow({ status: 'ended' }))).toBe('ended');
    expect(
      rowStatus(
        toolRow({ step: { ...toolRow().step, status: 'ended' } }),
      ),
    ).toBe('ended');
  });
});

describe('rowLabel', () => {
  const labels: Array<{
    step: string;
    detail?: Record<string, unknown>;
    label: string;
  }> = [
    { step: 'compact_history', label: 'Summarizing the conversation' },
    { step: 'rewrite_query', label: 'Rewriting the question' },
    { step: 'decompose_query', label: 'Splitting the question' },
    { step: 'hyde', label: 'Drafting a hypothetical answer' },
    {
      step: 'search',
      detail: { technique: 'dense' },
      label: 'Searching (dense)',
    },
    { step: 'search', label: 'Searching' },
    { step: 'rerank', label: 'Reranking' },
    { step: 'generate', label: 'Writing the answer' },
    { step: 'think', detail: { step: 2 }, label: 'Thinking (step 2)' },
    { step: 'something_new', label: 'something_new' },
  ];

  it.each(labels)('labels $step as "$label"', ({ step, detail, label }) => {
    expect(rowLabel(progressRow({ step, status: 'running', detail }), [])).toBe(
      label,
    );
  });

  it('labels a failed rerank as just reranking', () => {
    expect(
      rowLabel(progressRow({ step: 'rerank', status: 'error' }), []),
    ).toBe('Reranking');
  });

  it('counts the finished searches before a finished rerank', () => {
    const first = progressRow({ detail: { technique: 'dense', sources: 20 } });
    const second = progressRow({ detail: { technique: 'bm25', sources: 20 } });
    const rerank = progressRow({
      step: 'rerank',
      detail: { sources: 12 },
    });
    const rows = [first, second, rerank];

    expect(rowLabel(rerank, rows)).toBe('Reranking 40 → 12');
  });

  it('says reranking to a count when no search came first', () => {
    const rerank = progressRow({ step: 'rerank', detail: { sources: 4 } });

    expect(rowLabel(rerank, [rerank])).toBe('Reranking to 4');
  });

  it('labels a tool row by its tool', () => {
    expect(rowLabel(toolRow(), [])).toBe('Calling chunk_search');
  });
});

describe('rowDetail', () => {
  it('shows a finished rewrite', () => {
    expect(
      rowDetail(
        progressRow({
          step: 'rewrite_query',
          detail: { query: 'What is the rate?' },
        }),
      ),
    ).toBe('What is the rate?');
  });

  it('shows the decompose count', () => {
    expect(
      rowDetail(
        progressRow({ step: 'decompose_query', detail: { sub_questions: 3 } }),
      ),
    ).toBe('3 sub-questions');
    expect(
      rowDetail(
        progressRow({ step: 'decompose_query', detail: { sub_questions: 1 } }),
      ),
    ).toBe('1 sub-question');
  });

  it('shows the search source count', () => {
    expect(
      rowDetail(progressRow({ detail: { technique: 'dense', sources: 2 } })),
    ).toBe('2 sources');
    expect(
      rowDetail(progressRow({ detail: { technique: 'dense', sources: 1 } })),
    ).toBe('1 source');
  });

  it('shows nothing for another step or a tool row', () => {
    expect(rowDetail(progressRow({ step: 'generate', detail: {} }))).toBe(
      undefined,
    );
    expect(rowDetail(toolRow())).toBe(undefined);
  });
});

describe('currentLabel', () => {
  it('returns the latest running top-level row', () => {
    const rows: ActivityRow[] = [
      progressRow({ step: 'rewrite_query', status: 'done' }),
      progressRow({ step: 'generate', status: 'running', endedAt: undefined }),
    ];

    expect(currentLabel(rows)).toBe('Writing the answer');
  });

  it('looks into a running tool row children first', () => {
    const rows: ActivityRow[] = [
      toolRow({
        step: { ...toolRow().step, status: 'running' },
        endedAt: undefined,
        children: [
          progressRow({
            step: 'search',
            status: 'running',
            detail: { technique: 'dense' },
            endedAt: undefined,
          }),
        ],
      }),
    ];

    expect(currentLabel(rows)).toBe('Searching (dense)');
  });

  it('returns the tool label when no child is running', () => {
    const rows: ActivityRow[] = [
      toolRow({ step: { ...toolRow().step, status: 'running' }, endedAt: undefined }),
    ];

    expect(currentLabel(rows)).toBe('Calling chunk_search');
  });

  it('returns nothing when no row is running', () => {
    expect(currentLabel([progressRow()])).toBe(undefined);
  });
});

describe('activitySummary', () => {
  it('summarizes a pipeline answer by technique, reranked sources and time', () => {
    const rows: ActivityRow[] = [
      progressRow({ detail: { technique: 'dense', sources: 20 } }),
      progressRow({ detail: { technique: 'bm25', sources: 20 } }),
      progressRow({ step: 'rerank', detail: { sources: 12 } }),
    ];

    expect(activitySummary(rows, 'pipeline', 4200)).toBe(
      'Searched 2 techniques · 12 sources · 4.2s',
    );
  });

  it('sums the finished searches when no rerank finished', () => {
    const rows: ActivityRow[] = [
      progressRow({ detail: { technique: 'dense', sources: 7 } }),
      progressRow({ detail: { technique: 'bm25', sources: 5 } }),
    ];

    expect(activitySummary(rows, 'pipeline', 1200)).toBe(
      'Searched 2 techniques · 12 sources · 1.2s',
    );
  });

  it('uses singular counts and drops zero parts', () => {
    const rows: ActivityRow[] = [
      progressRow({ detail: { technique: 'dense', sources: 1 } }),
    ];

    expect(activitySummary(rows, 'pipeline', 800)).toBe(
      'Searched 1 technique · 1 source · 800 ms',
    );
    expect(activitySummary([], 'pipeline', 1200)).toBe('1.2s');
  });

  it('summarizes an agent answer by steps, tool calls, distinct sources and time', () => {
    const rows: ActivityRow[] = [
      toolRow({
        step: {
          ...toolRow().step,
          sources: [source(1, 'chunk-1'), source(2, 'chunk-2')],
        },
      }),
      progressRow({
        step: 'think',
        detail: { step: 1 },
        endedAt: 20,
      }),
      toolRow({
        step: {
          ...toolRow().step,
          step: 2,
          callId: 'call-2',
          sources: [source(3, 'chunk-2'), source(4, 'chunk-3')],
        },
      }),
      progressRow({
        step: 'think',
        detail: { step: 2 },
        endedAt: 40,
      }),
    ];

    expect(activitySummary(rows, 'agent', 7800)).toBe(
      '2 steps · 2 tool calls · 3 sources · 7.8s',
    );
  });

  it('drops an agent count that is zero', () => {
    const rows: ActivityRow[] = [
      toolRow({
        step: {
          ...toolRow().step,
          sources: [source(1, 'chunk-1')],
        },
      }),
    ];

    expect(activitySummary(rows, 'agent', 2000)).toBe(
      '1 tool call · 1 source · 2.0s',
    );
    expect(activitySummary([], 'agent', 2000)).toBe('2.0s');
  });
});
