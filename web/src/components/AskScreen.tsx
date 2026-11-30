import { useCallback, useEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react';
import { ArrowUp, Plus, Square, User } from 'lucide-react';

import {
  describeError,
  getConversation,
  isAbortError,
  isNotFound,
  isUnauthorized,
  streamAnswer,
} from '../api/client';
import { CONVERSATION_GONE_NOTICE } from '../conversations';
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
  const abortRef = useRef<AbortController | null>(null);
  const sourceButtonRef = useRef<HTMLButtonElement | null>(null);
  const nextId = useRef(0);
  const sources = useSources(apiKey, onUnauthorized);
  const {
    conversationId,
    conversations,
    ensureConversation,
    openConversation,
    forgetConversation,
    startNewConversation,
  } = useConversation(apiKey, principal.id);

  useEffect(() => {
    if (selectedSource) return;
    if (sourceButtonRef.current?.isConnected) {
      sourceButtonRef.current.focus();
    }
  }, [selectedSource]);

  const openSource = useCallback<OpenSource>((source, trigger) => {
    sourceButtonRef.current = trigger;
    setSelectedSource(source);
  }, []);

  function updateTurn(id: string, update: (turn: Turn) => Turn) {
    setTurns((current) =>
      current.map((turn) => (turn.id === id ? update(turn) : turn)),
    );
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
    abortRef.current?.abort();
    abortRef.current = null;
    setStreaming(false);
    setSelectedSource(null);
  }

  function dropConversation(id: string, notice: string) {
    if (!forgetConversation(id)) return;
    resetActiveAnswer();
    setTurns([]);
    setConversationNotice(notice);
  }

  function handleConversationGone(id: string) {
    // The sidebar shows its own notice for a Conversation it could not reopen.
    dropConversation(id, '');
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

  async function submitQuestion() {
    const text = question.trim();
    if (!text || streaming) return;

    const id = String(++nextId.current);
    setTurns((current) => [
      ...current,
      {
        id,
        question: text,
        answer: '',
        citations: [],
        status: 'streaming',
        error: '',
      },
    ]);
    setQuestion('');
    setStreaming(true);

    const controller = new AbortController();
    abortRef.current = controller;

    let conversationId: string | null = null;
    try {
      conversationId = await ensureConversation(text);
      if (!conversationId || controller.signal.aborted) return;

      const askedIn = conversationId;
      setConversationNotice('');

      await streamAnswer(
        text,
        apiKey,
        {
          onToken: (delta) => {
            updateTurn(id, (turn) => ({ ...turn, answer: turn.answer + delta }));
          },
          onCitation: (citation) => {
            updateTurn(id, (turn) =>
              turn.citations.some((known) => known.marker === citation.marker)
                ? turn
                : { ...turn, citations: [...turn.citations, citation] },
            );
          },
          onDone: (answer) => {
            updateTurn(id, (turn) => ({ ...turn, answer, status: 'done' }));
            void loadRewrittenQuery(id, askedIn, text);
          },
          onError: (message) => {
            updateTurn(id, (turn) => ({ ...turn, status: 'error', error: message }));
          },
        },
        {
          conversationId: askedIn,
          retrievalConfig: FOLLOW_UP_RETRIEVAL,
          signal: controller.signal,
        },
      );
    } catch (err) {
      if (isAbortError(err)) {
        updateTurn(id, (turn) => ({ ...turn, status: 'stopped' }));
      } else if (isUnauthorized(err)) {
        onUnauthorized();
      } else if (isNotFound(err) && conversationId) {
        dropConversation(conversationId, CONVERSATION_GONE_NOTICE);
      } else {
        updateTurn(id, (turn) => ({
          ...turn,
          status: 'error',
          error: describeError(err),
        }));
      }
    } finally {
      updateTurn(id, (turn) =>
        turn.status === 'streaming'
          ? { ...turn, status: 'error', error: 'The answer stream ended before it finished.' }
          : turn,
      );
      if (abortRef.current === controller) {
        abortRef.current = null;
        setStreaming(false);
      }
    }
  }

  async function handleOpenConversation(id: string) {
    const conversation = await openConversation(id);
    if (!conversation) return false;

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
    resetActiveAnswer();
    setTurns([]);
    startNewConversation();
    setConversationNotice('');
  }

  function toggleRewrittenQuery(id: string) {
    updateTurn(id, (turn) => ({ ...turn, rewriteOpen: !turn.rewriteOpen }));
  }

  function handleStop() {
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
      <section className="mx-auto flex w-full max-w-3xl flex-1 flex-col gap-6 overflow-y-auto px-4 py-6">
        {conversationNotice && (
          <p
            role="status"
            className="rounded-md border border-dashed bg-muted/40 px-3 py-2 text-sm text-muted-foreground"
          >
            {conversationNotice}
          </p>
        )}
        {turns.length === 0 && (
          <p className="my-auto text-center text-muted-foreground">
            Ask a question about the Documents you can read.
          </p>
        )}
        {turns.map((turn) => (
          <article className="space-y-4 border-b pb-6 last:border-b-0" key={turn.id}>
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
                  <p className="text-sm text-muted-foreground">Searching…</p>
                )}
                {turn.status === 'error' && (
                  <p className="text-sm text-destructive" role="alert">
                    {turn.error}
                  </p>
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
