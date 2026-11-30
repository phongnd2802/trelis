import { useEffect, useState } from 'react';
import { ChevronDown, Loader2 } from 'lucide-react';

import { citationSource } from '../citations';
import type {
  AgentStep,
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

interface AgentStepsProps {
  steps: AgentStep[];
  open: boolean;
  active: boolean;
  onToggle: () => void;
  onOpenSource: OpenSource;
  onResolveApproval: (
    step: AgentStep,
    decision: ToolApprovalDecision,
    remember: boolean,
  ) => void;
}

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
  onResolveApproval: AgentStepsProps['onResolveApproval'];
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
  if (step.status === 'running') return null;
  if (step.sources.length === 0) {
    return <p className="text-xs text-muted-foreground">No sources</p>;
  }

  return (
    <div className="flex flex-wrap items-center gap-1.5">
      <p className="text-xs text-muted-foreground">
        Found {step.sources.length}{' '}
        {step.sources.length === 1 ? 'source' : 'sources'}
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

interface AgentStepItemProps {
  step: AgentStep;
  active: boolean;
  onOpenSource: OpenSource;
  onResolveApproval: AgentStepsProps['onResolveApproval'];
}

function AgentStepItem({
  step,
  active,
  onOpenSource,
  onResolveApproval,
}: AgentStepItemProps) {
  const [expanded, setExpanded] = useState(false);
  const argumentsText = formatArguments(step.arguments);
  const lines = argumentsText.split('\n');
  const clipped = lines.length > ARGUMENT_LINES;
  const shown =
    expanded || !clipped
      ? argumentsText
      : `${lines.slice(0, ARGUMENT_LINES).join('\n')}\n…`;

  return (
    <li data-slot="agent-step" className="space-y-1.5">
      <div className="flex min-w-0 items-center gap-2">
        <span className="flex size-5 shrink-0 items-center justify-center rounded-full bg-muted text-[0.65rem] font-semibold text-muted-foreground">
          <span className="sr-only">Step </span>
          {step.step}
        </span>
        <span className="min-w-0 font-mono text-xs font-medium break-all">
          {step.tool}
        </span>
        {step.status === 'running' && active && (
          <>
            <Loader2
              aria-hidden="true"
              className="size-3.5 shrink-0 animate-spin text-muted-foreground motion-reduce:animate-none"
            />
            <span className="sr-only">Waiting for result</span>
          </>
        )}
      </div>
      {step.approval ? (
        <ToolApprovalCard
          step={step}
          approval={step.approval}
          onResolveApproval={onResolveApproval}
        />
      ) : (
        <>
          <pre
            data-slot="agent-step-arguments"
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
      <StepOutcome step={step} onOpenSource={onOpenSource} />
    </li>
  );
}

function stepKey(step: AgentStep): string {
  return `${step.step}:${step.callId}`;
}

/**
 * AgentSteps is an Agent Answer's disclosure of its tool calls: open while
 * the answer streams and collapsible once it is done.
 */
export function AgentSteps({
  steps,
  open,
  active,
  onToggle,
  onOpenSource,
  onResolveApproval,
}: AgentStepsProps) {
  if (steps.length === 0) return null;

  return (
    <section data-slot="agent-steps" className="rounded-lg border bg-muted/20">
      <Button
        type="button"
        variant="ghost"
        size="sm"
        aria-expanded={open}
        onClick={onToggle}
        className="w-full justify-start gap-1.5 px-2.5"
      >
        <ChevronDown
          aria-hidden="true"
          className={cn('transition-transform', !open && '-rotate-90')}
        />
        {open ? `Hide steps (${steps.length})` : `Show steps (${steps.length})`}
      </Button>
      {open && (
        <ol className="space-y-3 border-t px-2.5 py-3" aria-label="Agent steps">
          {steps.map((step) => (
            <AgentStepItem
              key={stepKey(step)}
              step={step}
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
