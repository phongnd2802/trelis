import { useEffect, useState } from 'react';
import { Check, ChevronDown, Circle, CircleAlert, Loader2 } from 'lucide-react';

import {
  activitySummary,
  formatDuration,
  plural,
  rowDetail,
  rowLabel,
  rowStatus,
  type ActivityRow,
  type ToolRow,
} from '../activity';
import { citationSource } from '../citations';
import type {
  AgentStep,
  AnswerMode,
  OpenSource,
  ToolApprovalDecision,
  ToolApprovalPrompt,
} from '../types';
import { cn } from '@/lib/utils';
import { Button } from './ui/button';
import { Checkbox } from './ui/checkbox';

// Arguments longer than this many lines are clipped until the reader expands
// them; an approval card always shows them whole.
const ARGUMENT_LINES = 6;

interface AnswerActivityProps {
  rows: ActivityRow[];
  mode: AnswerMode;
  open: boolean;
  active: boolean;
  failed: boolean;
  totalMs: number;
  onToggle: () => void;
  onOpenSource: OpenSource;
  onResolveApproval: ResolveApproval;
}

type ResolveApproval = (
  step: AgentStep,
  decision: ToolApprovalDecision,
  remember: boolean,
) => void;

/** formatArguments renders a tool's exact arguments as pretty JSON. */
function formatArguments(value: unknown): string {
  return JSON.stringify(value, null, 2) as string;
}

function secondsUntil(expiresAt: string): number {
  return Math.max(0, Math.ceil((Date.parse(expiresAt) - Date.now()) / 1000));
}

function formatCountdown(seconds: number): string {
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}`;
}

/**
 * useCountdown returns the whole seconds left before expiresAt, ticking once
 * a second while enabled.
 */
function useCountdown(expiresAt: string, enabled: boolean): number {
  const [remaining, setRemaining] = useState(() =>
    enabled ? secondsUntil(expiresAt) : 0,
  );

  useEffect(() => {
    if (!enabled) {
      setRemaining(0);
      return;
    }
    setRemaining(secondsUntil(expiresAt));
    const timer = setInterval(() => setRemaining(secondsUntil(expiresAt)), 1000);
    return () => clearInterval(timer);
  }, [expiresAt, enabled]);

  return remaining;
}

function approvalStatusText(
  approval: ToolApprovalPrompt,
  remaining: number,
): string {
  switch (approval.kind) {
    case 'pending':
      if (!approval.timed) return 'Waiting for your decision';
      return remaining > 0
        ? `Expires in ${formatCountdown(remaining)}`
        : 'Expired';
    case 'deciding':
      return 'Sending your decision…';
    case 'failed':
      return 'Could not send your decision';
    case 'settled':
      if (approval.status === 'approved') return 'Approved';
      if (approval.status === 'rejected') return 'Rejected';
      return 'Expired';
    case 'unavailable':
      return 'This approval is no longer pending';
    case 'ended':
      return approval.reason === 'stopped' ? 'Stopped' : 'Answer ended';
  }
}

interface ToolApprovalCardProps {
  step: AgentStep;
  approval: ToolApprovalPrompt;
  onResolveApproval: ResolveApproval;
}

/**
 * ToolApprovalCard asks the Principal to allow or refuse one External Tool
 * call, showing the exact arguments and the time left to decide.
 */
function ToolApprovalCard({
  step,
  approval,
  onResolveApproval,
}: ToolApprovalCardProps) {
  const [remember, setRemember] = useState(false);
  const timed = approval.kind === 'pending' && approval.timed;
  const remaining = useCountdown(
    approval.kind === 'pending' ? approval.expiresAt : '',
    timed,
  );
  const canDecide =
    approval.kind === 'pending' && (!approval.timed || remaining > 0);
  const showControls =
    approval.kind === 'pending' ||
    approval.kind === 'deciding' ||
    approval.kind === 'unavailable' ||
    approval.kind === 'ended';

  function resolve(decision: ToolApprovalDecision, remembered: boolean) {
    onResolveApproval(step, decision, remembered);
  }

  return (
    <div
      data-slot="tool-approval"
      role="group"
      aria-label={`Tool approval for ${step.tool}`}
      className="rounded-md border border-amber-500/60 bg-amber-50 p-2.5 dark:border-amber-400/40 dark:bg-amber-950/30"
    >
      <p className="text-xs font-semibold">Tool approval needed</p>
      <p className="mt-1 font-mono text-xs font-medium break-all">{step.tool}</p>
      <pre
        data-slot="tool-approval-arguments"
        className="mt-1 overflow-x-auto font-mono text-xs break-words whitespace-pre-wrap"
      >
        {formatArguments(step.arguments)}
      </pre>
      <p className="mt-2 text-xs text-muted-foreground">
        {approvalStatusText(approval, remaining)}
      </p>
      {showControls && (
        <div className="mt-2 space-y-2">
          <label className="flex items-start gap-2 text-xs">
            <Checkbox
              checked={
                approval.kind === 'deciding'
                  ? approval.remember
                  : remember
              }
              onCheckedChange={(value) => setRemember(value === true)}
              disabled={!canDecide}
              aria-label="Allow this tool for the rest of the Conversation"
              className="mt-0.5"
            />
            <span>Allow this tool for the rest of the Conversation</span>
          </label>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              size="sm"
              disabled={!canDecide}
              onClick={() => resolve('approve', remember)}
            >
              Approve
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={!canDecide}
              onClick={() => resolve('reject', false)}
            >
              Reject
            </Button>
          </div>
        </div>
      )}
      {approval.kind === 'failed' && (
        <div className="mt-2 flex flex-wrap items-center gap-2">
          <p className="text-xs break-words text-destructive">{approval.message}</p>
          <Button
            type="button"
            variant="outline"
            size="xs"
            onClick={() => resolve(approval.decision, approval.remember)}
          >
            Retry
          </Button>
        </div>
      )}
    </div>
  );
}

interface StepOutcomeProps {
  step: AgentStep;
  onOpenSource: OpenSource;
}

/** StepOutcome shows what a finished tool call found, or why it failed. */
function StepOutcome({ step, onOpenSource }: StepOutcomeProps) {
  if (step.status === 'error') {
    return (
      <p className="text-xs break-words text-destructive">
        {step.error || 'The tool failed.'}
      </p>
    );
  }
  if (step.status === 'running' || step.status === 'ended') return null;
  if (step.sources.length === 0) {
    return <p className="text-xs text-muted-foreground">No sources</p>;
  }

  return (
    <div className="flex flex-wrap items-center gap-1.5">
      <p className="text-xs text-muted-foreground">
        Found {plural(step.sources.length, 'source', 'sources')}
      </p>
      {step.sources.map((source) => (
        <Button
          key={source.marker}
          type="button"
          variant="outline"
          size="xs"
          className="h-5 px-1.5 font-mono text-[0.65rem]"
          aria-label={`Source ${source.marker}`}
          onClick={(event) =>
            onOpenSource(citationSource(source), event.currentTarget)
          }
        >
          [{source.marker}]
        </Button>
      ))}
    </div>
  );
}

function statusLabel(row: ActivityRow, active: boolean): string {
  const status = rowStatus(row);
  if (status === 'error') return 'Failed';
  if (status === 'done') return 'Done';
  if (status === 'running' && active) {
    return row.kind === 'tool' ? 'Waiting for result' : 'Running';
  }
  return 'Ended';
}

interface StatusIconProps {
  row: ActivityRow;
  active: boolean;
}

/** StatusIcon shows whether one row is running, finished, failed or ended. */
function StatusIcon({ row, active }: StatusIconProps) {
  const status = rowStatus(row);
  return (
    <span className="flex size-5 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground">
      {status === 'error' ? (
        <CircleAlert aria-hidden="true" className="size-3.5 text-destructive" />
      ) : status === 'done' ? (
        <Check aria-hidden="true" className="size-3.5" />
      ) : status === 'running' && active ? (
        <Loader2
          aria-hidden="true"
          className="size-3.5 animate-spin motion-reduce:animate-none"
        />
      ) : (
        <Circle aria-hidden="true" className="size-2.5" />
      )}
      <span className="sr-only">{statusLabel(row, active)}</span>
    </span>
  );
}

interface ActivityHeaderProps {
  row: ActivityRow;
  rows: readonly ActivityRow[];
  active: boolean;
}

/** ActivityHeader is one row's status, label, detail and duration. */
function ActivityHeader({ row, rows, active }: ActivityHeaderProps) {
  const detail = rowDetail(row);
  const duration =
    row.endedAt === undefined
      ? undefined
      : formatDuration(row.endedAt - row.startedAt);

  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
      <StatusIcon row={row} active={active} />
      <span className="min-w-0 text-xs font-medium break-words">
        {rowLabel(row, rows)}
      </span>
      {detail && (
        <span className="min-w-0 text-xs break-words text-muted-foreground">
          {detail}
        </span>
      )}
      {duration && (
        <span className="ml-auto shrink-0 text-xs text-muted-foreground tabular-nums">
          {duration}
        </span>
      )}
    </div>
  );
}

interface ActivityItemProps {
  row: ActivityRow;
  rows: readonly ActivityRow[];
  active: boolean;
  onOpenSource: OpenSource;
  onResolveApproval: ResolveApproval;
}

function ActivityItem({
  row,
  rows,
  active,
  onOpenSource,
  onResolveApproval,
}: ActivityItemProps) {
  const [expanded, setExpanded] = useState(false);

  if (row.kind === 'progress') {
    return (
      <li data-slot="activity-row">
        <ActivityHeader row={row} rows={rows} active={active} />
      </li>
    );
  }

  const tool: ToolRow = row;
  const argumentsText = formatArguments(tool.step.arguments);
  const lines = argumentsText.split('\n');
  const clipped = lines.length > ARGUMENT_LINES;
  const shown =
    expanded || !clipped
      ? argumentsText
      : `${lines.slice(0, ARGUMENT_LINES).join('\n')}\n…`;

  return (
    <li data-slot="activity-row" className="space-y-1.5">
      <ActivityHeader row={tool} rows={rows} active={active} />
      {tool.step.approval ? (
        <ToolApprovalCard
          step={tool.step}
          approval={tool.step.approval}
          onResolveApproval={onResolveApproval}
        />
      ) : (
        <>
          <pre
            data-slot="activity-tool-arguments"
            className={cn(
              'overflow-x-auto rounded-md bg-muted/60 p-2 font-mono text-xs',
              'break-words whitespace-pre-wrap',
            )}
          >
            {shown}
          </pre>
          {clipped && (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              aria-expanded={expanded}
              onClick={() => setExpanded((current) => !current)}
            >
              {expanded ? 'Show less' : 'Show more'}
            </Button>
          )}
        </>
      )}
      {tool.children && tool.children.length > 0 && (
        <ol
          aria-label={`${tool.step.tool} activity`}
          className="ml-6 space-y-2 border-l pl-3"
        >
          {tool.children.map((child, index) => (
            <ActivityItem
              key={index}
              row={child}
              rows={tool.children ?? []}
              active={active}
              onOpenSource={onOpenSource}
              onResolveApproval={onResolveApproval}
            />
          ))}
        </ol>
      )}
      <StepOutcome step={tool.step} onOpenSource={onOpenSource} />
    </li>
  );
}

/**
 * AnswerActivity is a streamed answer's timeline: one row per step, open while
 * the answer runs and collapsed into its summary once the answer is done.
 */
export function AnswerActivity({
  rows,
  mode,
  open,
  active,
  failed,
  totalMs,
  onToggle,
  onOpenSource,
  onResolveApproval,
}: AnswerActivityProps) {
  if (rows.length === 0) return null;

  return (
    <section data-slot="answer-activity" className="rounded-lg border bg-muted/20">
      {!active && (
        <Button
          type="button"
          variant="ghost"
          size="sm"
          aria-expanded={open}
          onClick={onToggle}
          className={cn(
            'w-full justify-start gap-1.5 px-2.5',
            failed && 'text-destructive',
          )}
        >
          <ChevronDown
            aria-hidden="true"
            className={cn('transition-transform', !open && '-rotate-90')}
          />
          <span className="min-w-0 text-left break-words whitespace-normal">
            {activitySummary(rows, mode, totalMs)}
          </span>
        </Button>
      )}
      {(active || open) && (
        <ol
          aria-label="Answer activity"
          className={cn('space-y-3 px-2.5 py-3', !active && 'border-t')}
        >
          {rows.map((row, index) => (
            <ActivityItem
              key={index}
              row={row}
              rows={rows}
              active={active}
              onOpenSource={onOpenSource}
              onResolveApproval={onResolveApproval}
            />
          ))}
        </ol>
      )}
    </section>
  );
}
