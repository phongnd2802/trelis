import {
  useCallback,
  useEffect,
  useImperativeHandle,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
  type Ref,
} from 'react';
import { ArrowUp, Check, Copy as CopyIcon, Square, User } from 'lucide-react';
import { toast } from 'sonner';

import {
  describeError,
  getConversation,
  isAbortError,
  isConflict,
  isNotFound,
  isUnauthorized,
  resolveToolApproval,
  streamAnswer,
} from '../api/client';
import { CONVERSATION_GONE_NOTICE } from '../conversations';
import { citationSelection } from '../citations';
import { EXAMPLE_QUESTIONS } from '../exampleQuestions';
import { useStickToBottom } from '../hooks/useStickToBottom';
import type { SourceCache } from '../sources';
import { readAnswerMode, saveAnswerMode } from '../storage';
import type {
  AgentStep,
  AnswerMode,
  Citation,
  Conversation,
  OpenSource,
  RetrievalConfig,
  SelectedSource,
  ToolApprovalDecision,
  ToolApprovalEvent,
  ToolApprovalPrompt,
  ToolApprovalResolvedEvent,
  ToolCallEvent,
  ToolResultEvent,
} from '../types';
import { AgentSteps } from './AgentSteps';
import { Markdown } from './Markdown';
import { SourceCards } from './SourceCards';
import { Button } from './ui/button';
import { Label } from './ui/label';
import { LoadingSkeleton } from './ui/loading-skeleton';
import { Textarea } from './ui/textarea';
import { ToggleGroup, ToggleGroupItem } from './ui/toggle-group';

/**
 * AskScreenHandle lets Workspace reset or replace the turns that live in
 * AskScreen when New conversation or a Recent pick changes the open
 * Conversation.
 */
export interface AskScreenHandle {
  /** resetConversation aborts the answer and clears the turns. */
  resetConversation: () => void;
  /** showConversation replaces the turns with a stored Conversation's. */
  showConversation: (conversation: Conversation) => void;
}

interface AskScreenProps {
  apiKey: string;
  active: boolean;
  onUnauthorized: () => void;
  onAnnounce: (message: string) => void;
  sources: SourceCache;
  selectedSource: SelectedSource | null;
  onOpenSource: (source: SelectedSource, trigger: HTMLButtonElement) => void;
  onCloseSource: () => void;
  ensureConversation: (question: string) => Promise<string | null>;
  forgetConversation: (id: string) => boolean;
  ref?: Ref<AskScreenHandle>;
}

type TurnStatus = 'streaming' | 'done' | 'error' | 'stopped';

interface Turn {
  id: string;
  question: string;
  answer: string;
  citations: Citation[];
  status: TurnStatus;
  error: string;
  conversationId?: string;
  mode?: AnswerMode;
  steps: AgentStep[];
  stepsOpen: boolean;
  withheld?: boolean;
  rewrittenQuery?: string;
  rewriteOpen?: boolean;
}

interface RetryTarget {
  question: string;
  conversationId?: string;
  mode?: AnswerMode;
}

const ANSWER_MODES: ReadonlyArray<{ value: AnswerMode; label: string }> = [
  { value: 'pipeline', label: 'Pipeline' },
  { value: 'agent', label: 'Agent' },
];

function isAnswerMode(value: string): value is AnswerMode {
  return value === 'pipeline' || value === 'agent';
}

function newStep(
  step: number,
  callId: string,
  tool: string,
  args: unknown,
): AgentStep {
  return {
    step,
    callId,
    tool,
    arguments: args,
    status: 'running',
    sources: [],
  };
}

/** latestRunningStep is the last step with callId that has no result yet. */
function latestRunningStep(steps: AgentStep[], callId: string): number {
  for (let index = steps.length - 1; index >= 0; index -= 1) {
    const step = steps[index];
    if (step.callId === callId && step.status === 'running') return index;
  }
  return -1;
}

function turnScrollRevision(turns: Turn[]): string {
  return turns
    .map(
      (turn) =>
        `${turn.status}:${turn.answer.length}:${turn.citations.length}:${turn.steps
          .map(
            (step) =>
              `${step.status}:${step.sources.length}:${step.approval?.kind ?? ''}`,
          )
          .join(',')}`,
    )
    .join('|');
}

// dense is the server's default, so a follow-up only adds query_rewrite.
const FOLLOW_UP_RETRIEVAL: RetrievalConfig = {
  techniques: ['dense', 'query_rewrite'],
};

const WITHHELD_NOTICE =
  'This answer is withheld because you can no longer read one of its sources.';
const STREAM_ENDED = 'The answer stream ended before it finished.';
const COPY_FAILED = 'Could not copy the answer.';
const FAILURE_TOAST = 'answer-failure';

/**
 * AskScreen renders the question form and each question's streamed Pipeline
 * or Agent Answer, with citation buttons that open the cited Document preview
 * with the Chunk marked and Tool Approval cards inside an Agent Answer's
 * steps.
 */
export function AskScreen({
  apiKey,
  active,
  onUnauthorized,
  onAnnounce,
  sources,
  selectedSource,
  onOpenSource,
  onCloseSource,
  ensureConversation,
  forgetConversation,
  ref,
}: AskScreenProps) {
  const [turns, setTurns] = useState<Turn[]>([]);
  const [question, setQuestion] = useState('');
  const [streaming, setStreaming] = useState(false);
  const [mode, setMode] = useState<AnswerMode>(() => readAnswerMode());
  const [conversationNotice, setConversationNotice] = useState('');
  const [copiedTurn, setCopiedTurn] = useState<string | null>(null);
  const [copiedNonce, setCopiedNonce] = useState(0);
  const abortRef = useRef<AbortController | null>(null);
  const sourceButtonRef = useRef<HTMLButtonElement | null>(null);
  const questionRef = useRef<HTMLTextAreaElement | null>(null);
  const answersRef = useRef<HTMLElement | null>(null);
  const copiedTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const nextId = useRef(0);
  const settledTurns = useRef(new Set<string>());
  const activeTurn = useRef<string | null>(null);
  const openConversationId = useRef<string | null>(null);

  const scrollRevision = turnScrollRevision(turns);
  const scrollReset = turns.map((turn) => turn.id).join(',');
  // The revision changes on tokens, citations, steps or status; the reset
  // changes when a turn joins the conversation.
  useStickToBottom(answersRef, scrollRevision, scrollReset);

  useEffect(() => {
    if (selectedSource) return;
    if (sourceButtonRef.current?.isConnected) {
      sourceButtonRef.current.focus();
    }
  }, [selectedSource]);

  useEffect(
    () => () => {
      if (activeTurn.current) settledTurns.current.add(activeTurn.current);
      abortRef.current?.abort();
      abortRef.current = null;
      if (copiedTimer.current) clearTimeout(copiedTimer.current);
      toast.dismiss(FAILURE_TOAST);
    },
    [],
  );

  const openSource = useCallback(
    (source: SelectedSource, trigger: HTMLButtonElement) => {
      sourceButtonRef.current = trigger;
      onOpenSource(source, trigger);
    },
    [onOpenSource],
  );

  const openSourceRef = useRef(openSource);
  const turnCitationsRef = useRef(new Map<string, Citation[]>());
  const turnOpenersRef = useRef(new Map<string, OpenSource>());

  useEffect(() => {
    openSourceRef.current = openSource;
  }, [openSource]);

  useEffect(() => {
    const active = new Set(turns.map((turn) => turn.id));
    for (const turn of turns) {
      turnCitationsRef.current.set(turn.id, turn.citations);
    }
    for (const id of turnOpenersRef.current.keys()) {
      if (!active.has(id)) {
        turnOpenersRef.current.delete(id);
        turnCitationsRef.current.delete(id);
      }
    }
  }, [turns]);

  // One opener per turn keeps its citation chips mounted while an answer
  // streams and the source panel opens; it reads the turn's current citations
  // at click time.
  function openerFor(turn: Turn): OpenSource {
    const known = turnOpenersRef.current.get(turn.id);
    if (known) return known;
    const opener: OpenSource = (source, trigger) =>
      openSourceRef.current(
        citationSelection(source, turnCitationsRef.current.get(turn.id) ?? []),
        trigger,
      );
    turnOpenersRef.current.set(turn.id, opener);
    return opener;
  }

  function updateTurn(id: string, update: (turn: Turn) => Turn) {
    setTurns((current) =>
      current.map((turn) => (turn.id === id ? update(turn) : turn)),
    );
  }

  function updateApproval(
    turnId: string,
    approvalId: string,
    update: (approval: ToolApprovalPrompt) => ToolApprovalPrompt,
  ) {
    updateTurn(turnId, (turn) => ({
      ...turn,
      steps: turn.steps.map((step) =>
        step.approval?.id === approvalId
          ? { ...step, approval: update(step.approval) }
          : step,
      ),
    }));
  }

  function toggleSteps(id: string) {
    updateTurn(id, (turn) => ({ ...turn, stepsOpen: !turn.stepsOpen }));
  }

  async function resolveApproval(
    turnId: string,
    step: AgentStep,
    decision: ToolApprovalDecision,
    remember: boolean,
  ) {
    const approval = step.approval;
    if (!approval) return;
    updateApproval(turnId, approval.id, (current) =>
      current.kind === 'ended'
        ? current
        : { kind: 'deciding', id: current.id, decision, remember },
    );

    try {
      const resolved = await resolveToolApproval(
        apiKey,
        approval.id,
        decision,
        remember,
      );
      updateApproval(turnId, approval.id, (current) =>
        current.kind === 'settled' || current.kind === 'ended'
          ? current
          : { kind: 'settled', id: current.id, status: resolved.status },
      );
    } catch (err) {
      if (isUnauthorized(err)) {
        onUnauthorized();
        return;
      }
      updateApproval(turnId, approval.id, (current) => {
        if (current.kind === 'settled' || current.kind === 'ended') {
          return current;
        }
        if (isConflict(err)) return { kind: 'unavailable', id: current.id };
        return {
          kind: 'failed',
          id: current.id,
          decision,
          remember,
          message: describeError(err),
        };
      });
    }
  }

  function chooseExample(example: string) {
    setQuestion(example);
    questionRef.current?.focus();
  }

  function chooseMode(next: AnswerMode) {
    setMode(next);
    saveAnswerMode(next);
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    submitQuestion();
  }

  function handleKeyDown(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (event.key !== 'Enter' || event.shiftKey) return;
    if (event.nativeEvent.isComposing || event.keyCode === 229) return;
    event.preventDefault();
    submitQuestion();
  }

  function resetActiveAnswer() {
    // A pending Tool Approval is abandoned here: the server's gate keeps
    // waiting until it expires, which is acceptable.
    if (activeTurn.current) settledTurns.current.add(activeTurn.current);
    abortRef.current?.abort();
    abortRef.current = null;
    setStreaming(false);
    onCloseSource();
  }

  function dropConversation(id: string, notice: string) {
    if (!forgetConversation(id)) return;
    toast.dismiss(FAILURE_TOAST);
    openConversationId.current = null;
    resetActiveAnswer();
    setTurns([]);
    setConversationNotice(notice);
    if (notice) onAnnounce(notice);
  }

  function settleTurn(
    id: string,
    status: Exclude<TurnStatus, 'streaming'>,
    message = '',
    retry?: RetryTarget,
  ): boolean {
    if (settledTurns.current.has(id)) return false;
    settledTurns.current.add(id);
    updateTurn(id, (turn) => ({
      ...turn,
      status,
      error: status === 'error' ? message : '',
      stepsOpen: status === 'done' ? false : turn.stepsOpen,
      steps: turn.steps.map((step) => {
        const approval = step.approval;
        if (
          !approval ||
          approval.kind === 'settled' ||
          approval.kind === 'unavailable' ||
          approval.kind === 'ended'
        ) {
          return step;
        }
        return {
          ...step,
          approval: {
            kind: 'ended',
            id: approval.id,
            reason: status === 'stopped' ? 'stopped' : 'answer-ended',
          },
        };
      }),
    }));

    if (status === 'done') {
      onAnnounce('Answer ready');
    } else if (status === 'stopped') {
      onAnnounce('Stopped');
    } else {
      onAnnounce('Answer failed');
      toast.error(message, {
        id: FAILURE_TOAST,
        action: {
          label: 'Retry',
          onClick: () => retryAnswer(retry),
        },
      });
    }
    return true;
  }

  function retryAnswer(target?: RetryTarget) {
    if (!target) return;
    const open = openConversationId.current;
    if (
      target.conversationId
        ? open !== target.conversationId
        : open !== null
    ) {
      toast.dismiss(FAILURE_TOAST);
      return;
    }
    void submitQuestion(target.question, target.mode);
  }

  async function loadRewrittenQuery(
    turnId: string,
    conversation: string,
    question: string,
  ) {
    try {
      const loaded = await getConversation(apiKey, conversation);
      const recorded = [...loaded.turns]
        .reverse()
        .find((turn) => turn.question.trim() === question.trim());
      const rewritten = recorded?.rewritten_query;
      if (rewritten && rewritten.trim() !== question.trim()) {
        updateTurn(turnId, (turn) => ({ ...turn, rewrittenQuery: rewritten }));
      }
    } catch (err) {
      if (isUnauthorized(err)) {
        onUnauthorized();
      } else if (isNotFound(err)) {
        dropConversation(conversation, CONVERSATION_GONE_NOTICE);
      }
    }
  }

  async function copyAnswer(turn: Turn) {
    try {
      await navigator.clipboard.writeText(turn.answer);
      setCopiedTurn(turn.id);
      setCopiedNonce((nonce) => nonce + 1);
      if (copiedTimer.current) clearTimeout(copiedTimer.current);
      copiedTimer.current = setTimeout(() => setCopiedTurn(null), 2000);
    } catch {
      toast.error(COPY_FAILED);
    }
  }

  async function submitQuestion(text = question, askedMode: AnswerMode = mode) {
    const trimmed = text.trim();
    if (!trimmed || abortRef.current) return;

    const id = String(++nextId.current);
    activeTurn.current = id;
    setTurns((current) => [
      ...current,
      {
        id,
        question: trimmed,
        answer: '',
        citations: [],
        status: 'streaming',
        error: '',
        mode: askedMode,
        steps: [],
        stepsOpen: true,
      },
    ]);
    setQuestion('');
    setStreaming(true);
    onAnnounce('Searching…');

    const controller = new AbortController();
    abortRef.current = controller;

    let conversationId: string | null = null;
    try {
      conversationId = await ensureConversation(trimmed);
      if (!conversationId || controller.signal.aborted) {
        if (controller.signal.aborted) settleTurn(id, 'stopped');
        return;
      }

      const askedIn = conversationId;
      openConversationId.current = askedIn;
      updateTurn(id, (turn) => ({ ...turn, conversationId: askedIn }));
      setConversationNotice('');

      await streamAnswer(
        trimmed,
        apiKey,
        {
          onToolCall: (call: ToolCallEvent) => {
            if (settledTurns.current.has(id)) return;
            updateTurn(id, (turn) => ({
              ...turn,
              stepsOpen: true,
              steps: [
                ...turn.steps,
                newStep(call.step, call.call_id, call.tool, call.arguments),
              ],
            }));
            onAnnounce(`Calling ${call.tool}`);
          },
          onToolApproval: (approval: ToolApprovalEvent) => {
            if (settledTurns.current.has(id)) return;
            updateTurn(id, (turn) => {
              const index = latestRunningStep(turn.steps, approval.call_id);
              if (index === -1) return turn;
              return {
                ...turn,
                stepsOpen: true,
                steps: turn.steps.map((step, at) => {
                  if (at !== index) return step;
                  const pending: ToolApprovalPrompt = {
                    kind: 'pending',
                    id: approval.approval_id,
                    expiresAt: approval.expires_at,
                    timed: Date.parse(approval.expires_at) > Date.now(),
                  };
                  return { ...step, approval: pending };
                }),
              };
            });
            onAnnounce(`Tool approval needed: ${approval.tool}`);
          },
          onToolApprovalResolved: (resolved: ToolApprovalResolvedEvent) => {
            if (settledTurns.current.has(id)) return;
            updateApproval(id, resolved.approval_id, (approval) => ({
              kind: 'settled',
              id: approval.id,
              status: resolved.status,
            }));
          },
          onToolResult: (result: ToolResultEvent) => {
            if (settledTurns.current.has(id)) return;
            updateTurn(id, (turn) => {
              const index = latestRunningStep(turn.steps, result.call_id);
              if (index === -1) return turn;
              return {
                ...turn,
                steps: turn.steps.map((step, at) =>
                  at === index
                    ? {
                        ...step,
                        status: result.error ? 'error' : 'done',
                        sources: result.sources,
                        error: result.error,
                      }
                    : step,
                ),
              };
            });
          },
          onToken: (delta) => {
            if (settledTurns.current.has(id)) return;
            updateTurn(id, (turn) => ({ ...turn, answer: turn.answer + delta }));
          },
          onCitation: (citation) => {
            if (settledTurns.current.has(id)) return;
            updateTurn(id, (turn) =>
              turn.citations.some((known) => known.marker === citation.marker)
                ? turn
                : { ...turn, citations: [...turn.citations, citation] },
            );
          },
          onDone: (answer) => {
            if (settledTurns.current.has(id)) return;
            updateTurn(id, (turn) => ({ ...turn, answer }));
            if (!settleTurn(id, 'done')) return;
            void loadRewrittenQuery(id, askedIn, trimmed);
          },
          onError: (message) => {
            settleTurn(id, 'error', message, {
              question: trimmed,
              conversationId: askedIn,
              mode: askedMode,
            });
          },
        },
        {
          conversationId: askedIn,
          retrievalConfig:
            askedMode === 'pipeline' ? FOLLOW_UP_RETRIEVAL : undefined,
          mode: askedMode,
          signal: controller.signal,
        },
      );
    } catch (err) {
      if (controller.signal.aborted || isAbortError(err)) {
        settleTurn(id, 'stopped');
      } else if (isUnauthorized(err)) {
        settledTurns.current.add(id);
        onUnauthorized();
      } else if (isNotFound(err) && conversationId) {
        settledTurns.current.add(id);
        dropConversation(conversationId, CONVERSATION_GONE_NOTICE);
      } else {
        settleTurn(id, 'error', describeError(err), {
          question: trimmed,
          conversationId: conversationId ?? undefined,
          mode: askedMode,
        });
      }
    } finally {
      settleTurn(id, 'error', STREAM_ENDED, {
        question: trimmed,
        conversationId: conversationId ?? undefined,
        mode: askedMode,
      });
      if (abortRef.current === controller) {
        abortRef.current = null;
        setStreaming(false);
      }
      if (activeTurn.current === id) activeTurn.current = null;
    }
  }

  function showConversation(conversation: Conversation) {
    toast.dismiss(FAILURE_TOAST);
    openConversationId.current = conversation.id;
    resetActiveAnswer();
    setTurns(
      conversation.turns.map(
        (turn): Turn => ({
          id: String(++nextId.current),
          question: turn.question,
          answer: turn.answer,
          citations: [],
          status: 'done',
          error: '',
          steps: [],
          stepsOpen: false,
          withheld: turn.withheld,
          rewrittenQuery: turn.rewritten_query,
          rewriteOpen: false,
        }),
      ),
    );
    setConversationNotice('');
  }

  function resetConversation() {
    toast.dismiss(FAILURE_TOAST);
    openConversationId.current = null;
    resetActiveAnswer();
    setTurns([]);
    setConversationNotice('');
  }

  useImperativeHandle(ref, () => ({
    resetConversation,
    showConversation,
  }));

  function toggleRewrittenQuery(id: string) {
    updateTurn(id, (turn) => ({ ...turn, rewriteOpen: !turn.rewriteOpen }));
  }

  function handleStop() {
    if (activeTurn.current) settleTurn(activeTurn.current, 'stopped');
    abortRef.current?.abort();
  }

  return (
    <>
      <section
        ref={answersRef}
        className="mx-auto flex w-full max-w-3xl flex-1 flex-col gap-6 overflow-y-auto px-4 py-6"
      >
        {conversationNotice && (
          <p
            role="status"
            className="rounded-md border border-dashed bg-muted/40 px-3 py-2 text-sm text-muted-foreground"
          >
            {conversationNotice}
          </p>
        )}
        {turns.length === 0 && (
          <div className="my-auto flex flex-col items-center gap-5 px-2 text-center">
            <div className="space-y-1">
              <h2 className="text-lg font-semibold">Ask your Documents</h2>
              <p className="text-sm text-muted-foreground">
                Answers cite the Documents you can read.
              </p>
            </div>
            <div className="flex w-full max-w-md flex-col gap-2">
              {EXAMPLE_QUESTIONS.map((example) => (
                <Button
                  key={example}
                  type="button"
                  variant="outline"
                  className="h-auto justify-start px-3 py-2 text-left whitespace-normal"
                  onClick={() => chooseExample(example)}
                >
                  {example}
                </Button>
              ))}
            </div>
          </div>
        )}
        {turns.map((turn) => {
          const openTurnSource = openerFor(turn);
          return (
            <article
              className="space-y-4 border-b pb-6 last:border-b-0"
              key={turn.id}
              aria-busy={turn.status === 'streaming'}
            >
              <div className="flex items-start gap-2.5">
                <span
                  aria-hidden="true"
                  className="flex size-7 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground"
                >
                  <User className="size-4" />
                </span>
                <h2 className="min-w-0 flex-1 text-question font-semibold">
                  {turn.question}
                </h2>
              </div>
              <div className="flex items-start gap-2.5">
                <span
                  aria-hidden="true"
                  className="flex size-7 shrink-0 items-center justify-center rounded-full bg-primary text-xs font-bold text-primary-foreground"
                >
                  T
                </span>
                <div className="min-w-0 flex-1 space-y-3">
                  {turn.steps.length > 0 && (
                    <AgentSteps
                      steps={turn.steps}
                      open={turn.stepsOpen}
                      active={turn.status === 'streaming'}
                      onToggle={() => toggleSteps(turn.id)}
                      onOpenSource={openTurnSource}
                      onResolveApproval={(step, decision, remember) =>
                        void resolveApproval(turn.id, step, decision, remember)
                      }
                    />
                  )}
                  {turn.withheld ? (
                    <p className="text-sm text-muted-foreground">{WITHHELD_NOTICE}</p>
                  ) : (
                    turn.answer && (
                      <Markdown
                        citations={turn.citations}
                        sources={sources}
                        onOpenSource={openTurnSource}
                        cursor={turn.status === 'streaming'}
                        hoverPreview={active}
                      >
                        {turn.answer}
                      </Markdown>
                    )
                  )}
                  {turn.citations.length > 0 && (
                    <SourceCards
                      citations={turn.citations}
                      sources={sources}
                      onOpenSource={openTurnSource}
                    />
                  )}
                  {turn.status === 'done' && !turn.withheld && (
                    <div className="flex items-center gap-1">
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        aria-label="Copy answer"
                        onClick={() => void copyAnswer(turn)}
                      >
                        {copiedTurn === turn.id ? (
                          <Check aria-hidden="true" />
                        ) : (
                          <CopyIcon aria-hidden="true" />
                        )}
                        <span aria-hidden="true">
                          {copiedTurn === turn.id ? 'Copied' : 'Copy'}
                        </span>
                      </Button>
                      <span
                        className="sr-only"
                        aria-live="polite"
                        data-slot="copy-status"
                        key={copiedTurn === turn.id ? copiedNonce : 0}
                      >
                        {copiedTurn === turn.id ? 'Copied' : ''}
                      </span>
                    </div>
                  )}
                  {turn.rewrittenQuery && turn.rewrittenQuery !== turn.question && (
                    <div className="space-y-1">
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        aria-expanded={Boolean(turn.rewriteOpen)}
                        onClick={() => toggleRewrittenQuery(turn.id)}
                      >
                        {turn.rewriteOpen
                          ? 'Hide rewritten query'
                          : 'Show rewritten query'}
                      </Button>
                      {turn.rewriteOpen && (
                        <p className="text-sm break-words text-muted-foreground">
                          Searched for: {turn.rewrittenQuery}
                        </p>
                      )}
                    </div>
                  )}
                  {turn.status === 'streaming' &&
                    !turn.answer &&
                    turn.steps.length === 0 && (
                      <LoadingSkeleton
                        label="Searching…"
                        lines={['h-3 w-3/4', 'h-3 w-full', 'h-3 w-2/3']}
                      />
                    )}
                  {turn.status === 'streaming' &&
                    !turn.answer &&
                    turn.steps.length > 0 &&
                    turn.steps.every((step) => step.status !== 'running') && (
                      <LoadingSkeleton
                        label="Writing the answer…"
                        lines={['h-3 w-2/3', 'h-3 w-full']}
                      />
                    )}
                  {turn.status === 'error' && (
                    <div className="space-y-2">
                      <p className="text-sm break-words text-destructive" role="alert">
                        This answer failed: {turn.error}
                      </p>
                      <Button
                        type="button"
                        variant="outline"
                        size="xs"
                        onClick={() =>
                          retryAnswer({
                            question: turn.question,
                            conversationId: turn.conversationId,
                            mode: turn.mode,
                          })
                        }
                      >
                        Retry
                      </Button>
                    </div>
                  )}
                  {turn.status === 'stopped' && (
                    <p className="text-sm text-muted-foreground">Stopped.</p>
                  )}
                </div>
              </div>
            </article>
          );
        })}
      </section>

      <div className="shrink-0 border-t bg-background">
        <form className="mx-auto w-full max-w-3xl px-4 py-3" onSubmit={handleSubmit}>
          <Label htmlFor="question" className="sr-only">
            Question
          </Label>
          <div className="relative">
            <ToggleGroup
              type="single"
              value={mode}
              onValueChange={(value) => {
                if (isAnswerMode(value)) chooseMode(value);
              }}
              aria-label="Kind of answer"
              variant="outline"
              size="sm"
              className="absolute bottom-2 left-2 z-10 bg-background/95"
            >
              {ANSWER_MODES.map((option) => (
                <ToggleGroupItem key={option.value} value={option.value}>
                  {option.label}
                </ToggleGroupItem>
              ))}
            </ToggleGroup>
            <Textarea
              id="question"
              ref={questionRef}
              rows={3}
              className="max-h-40 min-h-20 resize-none overflow-y-auto pr-12 pb-12"
              value={question}
              onChange={(event) => setQuestion(event.target.value)}
              onKeyDown={handleKeyDown}
              placeholder="Ask about your Documents"
            />
            {streaming ? (
              <Button
                type="button"
                variant="outline"
                size="icon-sm"
                className="absolute right-2 bottom-2"
                aria-label="Stop"
                onClick={handleStop}
              >
                <Square />
              </Button>
            ) : (
              <Button
                type="submit"
                size="icon-sm"
                className="absolute right-2 bottom-2"
                aria-label="Ask"
                disabled={!question.trim()}
              >
                <ArrowUp />
              </Button>
            )}
          </div>
        </form>
      </div>
    </>
  );
}
