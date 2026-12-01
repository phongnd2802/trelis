import type {
  AgentStep,
  AnswerMode,
  ProgressEvent,
  ToolApprovalEvent,
  ToolApprovalPrompt,
  ToolApprovalResolvedEvent,
  ToolCallEvent,
  ToolResultEvent,
} from './types';

/** ActivityRowStatus is where one row of the answer activity timeline stands. */
export type ActivityRowStatus = 'running' | 'done' | 'error' | 'ended';

/** ProgressRow is one step of the answer's own work in the activity timeline. */
export interface ProgressRow {
  kind: 'progress';
  /** step is the progress event's step name. */
  step: string;
  status: ActivityRowStatus;
  /** detail is the small metadata the progress event carried. */
  detail?: Record<string, unknown>;
  /** startedAt is the ms timestamp the step's started event arrived at. */
  startedAt: number;
  /** endedAt is the ms timestamp its finished or failed event arrived at. */
  endedAt?: number;
}

/** ToolRow is one Agent Answer tool call in the activity timeline. */
export interface ToolRow {
  kind: 'tool';
  /** step is the tool call and what came of it. */
  step: AgentStep;
  /** startedAt is the ms timestamp its tool_call event arrived at. */
  startedAt: number;
  /** endedAt is the ms timestamp its tool_result event arrived at. */
  endedAt?: number;
  /** children are the progress rows the call reported while it ran. */
  children?: ProgressRow[];
}

/** ActivityRow is one step of a streamed answer's activity timeline. */
export type ActivityRow = ProgressRow | ToolRow;

/** rowStatus is where one row of the timeline stands. */
export function rowStatus(row: ActivityRow): ActivityRowStatus {
  return row.kind === 'tool' ? row.step.status : row.status;
}

function detailNumber(
  detail: Record<string, unknown> | undefined,
  field: string,
): number | undefined {
  const value = detail?.[field];
  return typeof value === 'number' ? value : undefined;
}

function detailText(
  detail: Record<string, unknown> | undefined,
  field: string,
): string | undefined {
  const value = detail?.[field];
  return typeof value === 'string' ? value : undefined;
}

/** identifyingDetail is the field pairing one progress step with its start. */
function identifyingDetail(
  step: string,
  detail?: Record<string, unknown>,
): string | undefined {
  if (step === 'search') return detailText(detail, 'technique');
  if (step === 'think') {
    const number = detailNumber(detail, 'step');
    return number === undefined ? undefined : String(number);
  }
  return undefined;
}

function matchesProgress(
  row: ProgressRow,
  step: string,
  identifying: string | undefined,
): boolean {
  if (row.step !== step) return false;
  return identifyingDetail(row.step, row.detail) === identifying;
}

interface RunningPosition {
  rowIndex: number;
  childIndex?: number;
}

/** findLatestRunningProgress locates the latest running row of this step. */
function findLatestRunningProgress(
  rows: readonly ActivityRow[],
  step: string,
  identifying: string | undefined,
): RunningPosition | undefined {
  for (let rowIndex = rows.length - 1; rowIndex >= 0; rowIndex -= 1) {
    const row = rows[rowIndex];
    if (row.kind === 'tool') {
      const children = row.children ?? [];
      for (let childIndex = children.length - 1; childIndex >= 0; childIndex -= 1) {
        const child = children[childIndex];
        if (
          child.status === 'running' &&
          matchesProgress(child, step, identifying)
        ) {
          return { rowIndex, childIndex };
        }
      }
    } else if (
      row.status === 'running' &&
      matchesProgress(row, step, identifying)
    ) {
      return { rowIndex };
    }
  }
  return undefined;
}

function updateProgressAt(
  rows: ActivityRow[],
  position: RunningPosition,
  update: (row: ProgressRow) => ProgressRow,
): ActivityRow[] {
  return rows.map((row, rowIndex) => {
    if (rowIndex !== position.rowIndex) return row;
    if (position.childIndex === undefined) {
      return update(row as ProgressRow);
    }
    const tool = row as ToolRow;
    return {
      ...tool,
      children: (tool.children ?? []).map((child, childIndex) =>
        childIndex === position.childIndex ? update(child) : child,
      ),
    };
  });
}

function latestRunningToolIndex(
  rows: readonly ActivityRow[],
  callId?: string,
): number {
  for (let index = rows.length - 1; index >= 0; index -= 1) {
    const row = rows[index];
    if (
      row.kind === 'tool' &&
      row.step.status === 'running' &&
      (callId === undefined || row.step.callId === callId)
    ) {
      return index;
    }
  }
  return -1;
}

/**
 * applyProgress folds one progress Answer Event into the timeline. A step
 * reported while a tool call runs is nested under that call, except think,
 * which always sits at the top level in arrival order.
 */
export function applyProgress(
  rows: ActivityRow[],
  event: ProgressEvent,
  now: number,
): ActivityRow[] {
  const identifying = identifyingDetail(event.step, event.detail);

  if (event.status === 'started') {
    const row: ProgressRow = {
      kind: 'progress',
      step: event.step,
      status: 'running',
      detail: event.detail,
      startedAt: now,
    };
    if (event.step !== 'think') {
      const toolIndex = latestRunningToolIndex(rows);
      if (toolIndex !== -1) {
        const tool = rows[toolIndex] as ToolRow;
        return rows.map((candidate, index) =>
          index === toolIndex
            ? { ...tool, children: [...(tool.children ?? []), row] }
            : candidate,
        );
      }
    }
    return [...rows, row];
  }

  const position = findLatestRunningProgress(rows, event.step, identifying);
  if (!position) return rows;

  const status: ActivityRowStatus =
    event.status === 'failed' ? 'error' : 'done';
  return updateProgressAt(rows, position, (row) => ({
    ...row,
    status,
    detail: event.detail ?? row.detail,
    endedAt: now,
  }));
}

/** applyToolCall adds one Agent tool call to the timeline as it starts. */
export function applyToolCall(
  rows: ActivityRow[],
  call: ToolCallEvent,
  now: number,
): ActivityRow[] {
  return [
    ...rows,
    {
      kind: 'tool',
      step: {
        step: call.step,
        callId: call.call_id,
        tool: call.tool,
        arguments: call.arguments,
        status: 'running',
        sources: [],
      },
      startedAt: now,
    },
  ];
}

/** applyToolApproval attaches a pending Tool Approval to its running call. */
export function applyToolApproval(
  rows: ActivityRow[],
  approval: ToolApprovalEvent,
  now: number,
): ActivityRow[] {
  const index = latestRunningToolIndex(rows, approval.call_id);
  if (index === -1) return rows;

  return rows.map((row, at) => {
    if (at !== index) return row;
    const tool = row as ToolRow;
    return {
      ...tool,
      step: {
        ...tool.step,
        approval: {
          kind: 'pending',
          id: approval.approval_id,
          expiresAt: approval.expires_at,
          timed: Date.parse(approval.expires_at) > now,
        },
      },
    };
  });
}

/**
 * updateApproval replaces the prompt of the Tool Approval approvalId, leaving
 * every other row alone.
 */
export function updateApproval(
  rows: ActivityRow[],
  approvalId: string,
  update: (approval: ToolApprovalPrompt) => ToolApprovalPrompt,
): ActivityRow[] {
  return rows.map((row) => {
    if (row.kind !== 'tool' || row.step.approval?.id !== approvalId) {
      return row;
    }
    return {
      ...row,
      step: { ...row.step, approval: update(row.step.approval) },
    };
  });
}

/** applyToolApprovalResolved settles the Tool Approval the event names. */
export function applyToolApprovalResolved(
  rows: ActivityRow[],
  resolved: ToolApprovalResolvedEvent,
): ActivityRow[] {
  return updateApproval(rows, resolved.approval_id, (approval) => ({
    kind: 'settled',
    id: approval.id,
    status: resolved.status,
  }));
}

/** applyToolResult finishes the latest running call with its sources or error. */
export function applyToolResult(
  rows: ActivityRow[],
  result: ToolResultEvent,
  now: number,
): ActivityRow[] {
  const index = latestRunningToolIndex(rows, result.call_id);
  if (index === -1) return rows;

  return rows.map((row, at) => {
    if (at !== index) return row;
    const tool = row as ToolRow;
    return {
      ...tool,
      endedAt: now,
      step: {
        ...tool.step,
        status: result.error ? 'error' : 'done',
        sources: result.sources,
        error: result.error,
      },
    };
  });
}

function endProgressRow(
  row: ProgressRow,
  now: number,
  status: ActivityRowStatus,
): ProgressRow {
  if (row.status !== 'running') return row;
  return { ...row, status, endedAt: now };
}

function endApproval(
  approval: ToolApprovalPrompt | undefined,
  settlement: 'done' | 'error' | 'stopped',
): ToolApprovalPrompt | undefined {
  if (!approval) return undefined;
  if (
    approval.kind !== 'pending' &&
    approval.kind !== 'deciding' &&
    approval.kind !== 'failed'
  ) {
    return approval;
  }
  return {
    kind: 'ended',
    id: approval.id,
    reason: settlement === 'stopped' ? 'stopped' : 'answer-ended',
  };
}

/**
 * endActivity ends every running row and any open Tool Approval when the
 * answer settles. A done or stopped answer leaves running rows ended; a
 * failed answer marks them failed.
 */
export function endActivity(
  rows: ActivityRow[],
  now: number,
  settlement: 'done' | 'error' | 'stopped',
): ActivityRow[] {
  const status: ActivityRowStatus = settlement === 'error' ? 'error' : 'ended';
  return rows.map((row) => {
    if (row.kind === 'progress') return endProgressRow(row, now, status);
    return {
      ...row,
      endedAt: row.endedAt ?? now,
      step: {
        ...row.step,
        status: row.step.status === 'running' ? status : row.step.status,
        approval: endApproval(row.step.approval, settlement),
      },
      children: row.children?.map((child) =>
        endProgressRow(child, now, status),
      ),
    };
  });
}

function finishedSearchSources(rows: readonly ActivityRow[]): number {
  let total = 0;
  for (const row of rows) {
    if (row.kind === 'tool') {
      total += finishedSearchSources(row.children ?? []);
    } else if (row.step === 'search' && row.status === 'done') {
      total += detailNumber(row.detail, 'sources') ?? 0;
    }
  }
  return total;
}

/** rowLabel names a row in words a reader understands. */
export function rowLabel(
  row: ActivityRow,
  rows: readonly ActivityRow[],
): string {
  if (row.kind === 'tool') return `Calling ${row.step.tool}`;

  switch (row.step) {
    case 'compact_history':
      return 'Summarizing the conversation';
    case 'rewrite_query':
      return 'Rewriting the question';
    case 'decompose_query':
      return 'Splitting the question';
    case 'hyde':
      return 'Drafting a hypothetical answer';
    case 'search': {
      const technique = detailText(row.detail, 'technique');
      return technique ? `Searching (${technique})` : 'Searching';
    }
    case 'rerank': {
      if (row.status !== 'done') return 'Reranking';
      const kept = detailNumber(row.detail, 'sources');
      if (kept === undefined) return 'Reranking';
      const index = rows.indexOf(row);
      const before = finishedSearchSources(
        rows.slice(0, index === -1 ? 0 : index),
      );
      return before === 0
        ? `Reranking to ${kept}`
        : `Reranking ${before} → ${kept}`;
    }
    case 'generate':
      return 'Writing the answer';
    case 'think': {
      const step = detailNumber(row.detail, 'step');
      return step === undefined ? 'Thinking' : `Thinking (step ${step})`;
    }
    default:
      return row.step;
  }
}

/** rowDetail is the muted second line of a row, when it has one. */
export function rowDetail(row: ActivityRow): string | undefined {
  if (row.kind === 'tool') return undefined;

  switch (row.step) {
    case 'rewrite_query':
      return detailText(row.detail, 'query');
    case 'decompose_query': {
      const count = detailNumber(row.detail, 'sub_questions');
      if (count === undefined) return undefined;
      return plural(count, 'sub-question', 'sub-questions');
    }
    case 'search': {
      const sources = detailNumber(row.detail, 'sources');
      if (sources === undefined) return undefined;
      return plural(sources, 'source', 'sources');
    }
    default:
      return undefined;
  }
}

/** formatDuration renders a duration in milliseconds or tenths of a second. */
export function formatDuration(ms: number): string {
  const safe = Math.max(0, ms);
  if (safe < 1000) return `${Math.round(safe)} ms`;
  return `${(safe / 1000).toFixed(1)}s`;
}

/** currentLabel is the label of the latest running row, if any. */
export function currentLabel(rows: readonly ActivityRow[]): string | undefined {
  for (let index = rows.length - 1; index >= 0; index -= 1) {
    const row = rows[index];
    if (row.kind === 'tool') {
      if (row.step.status !== 'running') continue;
      const children = row.children ?? [];
      for (let childIndex = children.length - 1; childIndex >= 0; childIndex -= 1) {
        const child = children[childIndex];
        if (child.status === 'running') return rowLabel(child, children);
      }
      return rowLabel(row, rows);
    }
    if (row.status === 'running') return rowLabel(row, rows);
  }
  return undefined;
}

/** plural formats count with the singular or plural noun. */
export function plural(count: number, one: string, many: string): string {
  return `${count} ${count === 1 ? one : many}`;
}

/**
 * activitySummary is the one-line collapsed description of the timeline: a
 * Pipeline Answer reports techniques, sources and time; an Agent Answer
 * reports steps, tool calls, distinct sources and time.
 */
export function activitySummary(
  rows: readonly ActivityRow[],
  mode: AnswerMode,
  totalMs: number,
): string {
  const parts: string[] = [];

  if (mode === 'agent') {
    const steps = rows.filter(
      (row) => row.kind === 'progress' && row.step === 'think',
    ).length;
    const tools = rows.filter((row) => row.kind === 'tool').length;
    const chunks = new Set<string>();
    for (const row of rows) {
      if (row.kind !== 'tool') continue;
      for (const source of row.step.sources) chunks.add(source.chunk_id);
    }
    if (steps > 0) parts.push(plural(steps, 'step', 'steps'));
    if (tools > 0) parts.push(plural(tools, 'tool call', 'tool calls'));
    if (chunks.size > 0) parts.push(plural(chunks.size, 'source', 'sources'));
  } else {
    const techniques = new Set<string>();
    let rerankSources: number | undefined;

    const visit = (list: readonly ActivityRow[]): void => {
      for (const row of list) {
        if (row.kind === 'tool') {
          visit(row.children ?? []);
          continue;
        }
        if (row.step === 'search') {
          const technique = detailText(row.detail, 'technique');
          if (technique) techniques.add(technique);
        } else if (row.step === 'rerank' && row.status === 'done') {
          rerankSources = detailNumber(row.detail, 'sources') ?? rerankSources;
        }
      }
    };
    visit(rows);

    if (techniques.size > 0) {
      parts.push(
        `Searched ${plural(techniques.size, 'technique', 'techniques')}`,
      );
    }
    const sources = rerankSources ?? finishedSearchSources(rows);
    if (sources > 0) parts.push(plural(sources, 'source', 'sources'));
  }

  parts.push(formatDuration(totalMs));
  return parts.join(' · ');
}
