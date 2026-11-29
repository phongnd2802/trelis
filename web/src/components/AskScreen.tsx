import { useEffect, useRef, useState, type FormEvent } from 'react';

import {
  describeError,
  isAbortError,
  isUnauthorized,
  streamAnswer,
} from '../api/client';
import { segmentAnswer } from '../answer';
import type { Citation, SelectedSource } from '../types';
import { AppShell } from './AppShell';
import { ChunkPanel } from './ChunkPanel';
import { Button } from './ui/button';
import { Label } from './ui/label';
import { Textarea } from './ui/textarea';

interface AskScreenProps {
  apiKey: string;
  principalName: string;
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
}

/**
 * AskScreen renders the question form and each question's streamed Pipeline
 * Answer with citation buttons that open the cited Chunk in a source panel.
 */
export function AskScreen({
  apiKey,
  principalName,
  onSignOut,
  onUnauthorized,
}: AskScreenProps) {
  const [turns, setTurns] = useState<Turn[]>([]);
  const [question, setQuestion] = useState('');
  const [streaming, setStreaming] = useState(false);
  const [selectedSource, setSelectedSource] = useState<SelectedSource | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const sourceButtonRef = useRef<HTMLButtonElement | null>(null);
  const nextId = useRef(0);

  useEffect(() => {
    if (selectedSource) return;
    if (sourceButtonRef.current?.isConnected) {
      sourceButtonRef.current.focus();
    }
  }, [selectedSource]);

  function updateTurn(id: string, update: (turn: Turn) => Turn) {
    setTurns((current) =>
      current.map((turn) => (turn.id === id ? update(turn) : turn)),
    );
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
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

    try {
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
          },
          onError: (message) => {
            updateTurn(id, (turn) => ({ ...turn, status: 'error', error: message }));
          },
        },
        controller.signal,
      );
    } catch (err) {
      if (isAbortError(err)) {
        updateTurn(id, (turn) => ({ ...turn, status: 'stopped' }));
      } else if (isUnauthorized(err)) {
        onUnauthorized();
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

  function handleStop() {
    abortRef.current?.abort();
  }

  return (
    <AppShell
      principalName={principalName}
      onSignOut={onSignOut}
      sourcePanel={
        selectedSource && (
          <ChunkPanel
            apiKey={apiKey}
            source={selectedSource}
            onClose={() => setSelectedSource(null)}
            onUnauthorized={onUnauthorized}
          />
        )
      }
    >
      <section className="mx-auto flex w-full max-w-3xl flex-1 flex-col gap-6 overflow-y-auto px-4 py-6">
        {turns.length === 0 && (
          <p className="my-auto text-center text-muted-foreground">
            Ask a question about the Documents you can read.
          </p>
        )}
        {turns.map((turn) => (
          <article className="space-y-3 border-b pb-6 last:border-b-0" key={turn.id}>
            <h2 className="text-question font-semibold">{turn.question}</h2>
            {turn.answer && (
              <div className="text-sm leading-relaxed whitespace-pre-wrap break-words">
                {segmentAnswer(turn.answer, turn.citations).map((segment, index) =>
                  segment.type === 'citation' ? (
                    <Button
                      key={`${turn.id}-${index}`}
                      type="button"
                      variant="outline"
                      size="xs"
                      className="mx-0.5 h-6 px-1.5 align-baseline font-normal"
                      aria-label={`Source ${segment.marker}`}
                      onClick={(event) => {
                        sourceButtonRef.current = event.currentTarget;
                        setSelectedSource({
                          marker: segment.marker,
                          chunkId: segment.chunkId,
                          documentId: segment.documentId,
                        });
                      }}
                    >
                      {segment.text}
                    </Button>
                  ) : (
                    <span key={`${turn.id}-${index}`}>{segment.text}</span>
                  ),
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
          </article>
        ))}
      </section>

      <div className="shrink-0 border-t bg-background">
        <form className="mx-auto w-full max-w-3xl space-y-2 px-4 py-3" onSubmit={handleSubmit}>
          <Label htmlFor="question" className="sr-only">
            Question
          </Label>
          <Textarea
            id="question"
            rows={3}
            className="resize-none"
            value={question}
            onChange={(event) => setQuestion(event.target.value)}
            placeholder="Ask about your Documents"
          />
          <div className="flex items-center gap-2">
            <Button type="submit" disabled={streaming || !question.trim()}>
              Ask
            </Button>
            {streaming && (
              <Button type="button" variant="outline" onClick={handleStop}>
                Stop
              </Button>
            )}
          </div>
        </form>
      </div>
    </AppShell>
  );
}
