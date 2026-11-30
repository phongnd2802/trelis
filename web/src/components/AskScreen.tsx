import { useCallback, useEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react';
import { ArrowUp, Check, Copy as CopyIcon, Plus, Square, User } from 'lucide-react';
import { toast } from 'sonner';

import {
  describeError,
  getConversation,
  isAbortError,
  isNotFound,
  isUnauthorized,
  streamAnswer,
} from '../api/client';
import { CONVERSATION_GONE_NOTICE } from '../conversations';
import { EXAMPLE_QUESTIONS } from '../exampleQuestions';
import { useStickToBottom } from '../hooks/useStickToBottom';
import { useSources } from '../sources';
import type {
  Citation,
  OpenSource,
  Principal,
  RetrievalConfig,
  SelectedSource,
} from '../types';
import { useConversation } from '../useConversation';
import { AppShell } from './AppShell';
import { ChunkPanel } from './ChunkPanel';
import { ConversationsSidebar } from './ConversationsSidebar';
import { DocumentsSidebar } from './DocumentsSidebar';
import { Markdown } from './Markdown';
import { SourceCards } from './SourceCards';
import { Button } from './ui/button';
import { Label } from './ui/label';
import { LoadingSkeleton } from './ui/loading-skeleton';
import { Textarea } from './ui/textarea';

interface AskScreenProps {
  apiKey: string;
  principal: Principal;
  onSignOut: () => void;
  onUnauthorized: () => void;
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
  withheld?: boolean;
  rewrittenQuery?: string;
  rewriteOpen?: boolean;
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
 * Answer with citation buttons that open the cited Chunk in a source panel.
 */
export function AskScreen({
  apiKey,
  principal,
  onSignOut,
  onUnauthorized,
}: AskScreenProps) {
  const [turns, setTurns] = useState<Turn[]>([]);
  const [question, setQuestion] = useState('');
  const [streaming, setStreaming] = useState(false);
  const [selectedSource, setSelectedSource] = useState<SelectedSource | null>(null);
  const [conversationNotice, setConversationNotice] = useState('');
  const [copiedTurn, setCopiedTurn] = useState<string | null>(null);
  const [copiedNonce, setCopiedNonce] = useState(0);
  const [announcement, setAnnouncement] = useState('');
  const abortRef = useRef<AbortController | null>(null);
  const sourceButtonRef = useRef<HTMLButtonElement | null>(null);
  const questionRef = useRef<HTMLTextAreaElement | null>(null);
  const answersRef = useRef<HTMLElement | null>(null);
  const copiedTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const nextId = useRef(0);
  const settledTurns = useRef(new Set<string>());
  const activeTurn = useRef<string | null>(null);
  const openConversationId = useRef<string | null>(null);
  const sources = useSources(apiKey, onUnauthorized);
  const {
    conversationId,
    conversations,
    ensureConversation,
    openConversation,
    forgetConversation,
    startNewConversation,
  } = useConversation(apiKey, principal.id);

  const scrollRevision = turns
    .map((turn) => `${turn.status}:${turn.answer.length}:${turn.citations.length}`)
    .join('|');
  const scrollReset = turns.map((turn) => turn.id).join(',');
  // The revision changes on tokens, citations or status; the reset changes
  // when a turn joins the conversation.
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

  const openSource = useCallback<OpenSource>((source, trigger) => {
    sourceButtonRef.current = trigger;
    setSelectedSource(source);
  }, []);

  function updateTurn(id: string, update: (turn: Turn) => Turn) {
    setTurns((current) =>
      current.map((turn) => (turn.id === id ? update(turn) : turn)),
    );
  }

  function chooseExample(example: string) {
    setQuestion(example);
    questionRef.current?.focus();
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
    if (activeTurn.current) settledTurns.current.add(activeTurn.current);
    abortRef.current?.abort();
    abortRef.current = null;
    setStreaming(false);
    setSelectedSource(null);
  }

  function dropConversation(id: string, notice: string) {
    if (!forgetConversation(id)) return;
    toast.dismiss(FAILURE_TOAST);
    openConversationId.current = null;
    resetActiveAnswer();
    setTurns([]);
    setConversationNotice(notice);
  }

  function handleConversationGone(id: string) {
    // The sidebar shows its own notice for a Conversation it could not reopen.
    dropConversation(id, '');
  }

  function announce(message: string) {
    setAnnouncement(message);
  }

  function settleTurn(
    id: string,
    status: Exclude<TurnStatus, 'streaming'>,
    message = '',
    failedQuestion = '',
    failedIn?: string,
  ): boolean {
    if (settledTurns.current.has(id)) return false;
    settledTurns.current.add(id);
    updateTurn(id, (turn) => ({
      ...turn,
      status,
      error: status === 'error' ? message : '',
    }));

    if (status === 'done') {
      announce('Answer ready');
    } else if (status === 'stopped') {
      announce('Stopped');
    } else {
      announce('Answer failed');
      toast.error(message, {
        id: FAILURE_TOAST,
        action: {
          label: 'Retry',
          onClick: () => retryAnswer(failedQuestion, failedIn),
        },
      });
    }
    return true;
  }

  function retryAnswer(failedQuestion: string, failedIn?: string) {
    const open = openConversationId.current;
    if (failedIn ? open !== failedIn : open !== null) {
      toast.dismiss(FAILURE_TOAST);
      return;
    }
    void submitQuestion(failedQuestion);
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

  async function submitQuestion(text = question) {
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
      },
    ]);
    setQuestion('');
    setStreaming(true);
    announce('Searching…');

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
            settleTurn(id, 'error', message, trimmed, askedIn);
          },
        },
        {
          conversationId: askedIn,
          retrievalConfig: FOLLOW_UP_RETRIEVAL,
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
        settleTurn(
          id,
          'error',
          describeError(err),
          trimmed,
          conversationId ?? undefined,
        );
      }
    } finally {
      settleTurn(
        id,
        'error',
        STREAM_ENDED,
        trimmed,
        conversationId ?? undefined,
      );
      if (abortRef.current === controller) {
        abortRef.current = null;
        setStreaming(false);
      }
      if (activeTurn.current === id) activeTurn.current = null;
    }
  }

  async function handleOpenConversation(id: string) {
    const conversation = await openConversation(id);
    if (!conversation) return false;

    toast.dismiss(FAILURE_TOAST);
    openConversationId.current = id;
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
          withheld: turn.withheld,
          rewrittenQuery: turn.rewritten_query,
          rewriteOpen: false,
        }),
      ),
    );
    setConversationNotice('');
    return true;
  }

  function handleNewConversation() {
    toast.dismiss(FAILURE_TOAST);
    openConversationId.current = null;
    resetActiveAnswer();
    setTurns([]);
    startNewConversation();
    setConversationNotice('');
  }

  function toggleRewrittenQuery(id: string) {
    updateTurn(id, (turn) => ({ ...turn, rewriteOpen: !turn.rewriteOpen }));
  }

  function handleStop() {
    if (activeTurn.current) settleTurn(activeTurn.current, 'stopped');
    abortRef.current?.abort();
  }

  return (
    <AppShell
      principalName={principal.name}
      onSignOut={onSignOut}
      sidebarContent={
        <>
          <ConversationsSidebar
            conversations={conversations}
            activeId={conversationId}
            onOpen={handleOpenConversation}
            onNew={handleNewConversation}
            onGone={handleConversationGone}
            onUnauthorized={onUnauthorized}
          />
          <DocumentsSidebar
            apiKey={apiKey}
            principal={principal}
            onUnauthorized={onUnauthorized}
          />
        </>
      }
      headerAction={
        <Button
          variant="outline"
          size="sm"
          className="md:hidden"
          onClick={handleNewConversation}
        >
          <Plus />
          New conversation
        </Button>
      }
      sourcePanel={
        selectedSource && (
          <ChunkPanel
            apiKey={apiKey}
            source={selectedSource}
            sources={sources}
            onClose={() => setSelectedSource(null)}
            onUnauthorized={onUnauthorized}
          />
        )
      }
    >
      <section
        ref={answersRef}
        className="mx-auto flex w-full max-w-3xl flex-1 flex-col gap-6 overflow-y-auto px-4 py-6"
      >
        <div
          className="sr-only"
          role="status"
          aria-live="polite"
          aria-atomic="true"
          data-slot="answer-status"
        >
          {announcement}
        </div>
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
        {turns.map((turn) => (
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
                {turn.withheld ? (
                  <p className="text-sm text-muted-foreground">{WITHHELD_NOTICE}</p>
                ) : (
                  turn.answer && (
                    <Markdown
                      citations={turn.citations}
                      sources={sources}
                      onOpenSource={openSource}
                      cursor={turn.status === 'streaming'}
                    >
                      {turn.answer}
                    </Markdown>
                  )
                )}
                {turn.citations.length > 0 && (
                  <SourceCards
                    citations={turn.citations}
                    sources={sources}
                    onOpenSource={openSource}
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
                {turn.status === 'streaming' && !turn.answer && (
                  <LoadingSkeleton
                    label="Searching…"
                    lines={['h-3 w-3/4', 'h-3 w-full', 'h-3 w-2/3']}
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
                        retryAnswer(turn.question, turn.conversationId)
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
        ))}
      </section>

      <div className="shrink-0 border-t bg-background">
        <form className="mx-auto w-full max-w-3xl px-4 py-3" onSubmit={handleSubmit}>
          <Label htmlFor="question" className="sr-only">
            Question
          </Label>
          <div className="relative">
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
    </AppShell>
  );
}
