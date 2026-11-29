import { useRef, useState, type FormEvent } from 'react';

import {
  describeError,
  isAbortError,
  isUnauthorized,
  streamAnswer,
} from '../api/client';
import { segmentAnswer } from '../answer';
import type { Citation, SelectedSource } from '../types';
import { ChunkPanel } from './ChunkPanel';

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
 * Answer with citation buttons that open the cited Chunk in a side panel.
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
  const nextId = useRef(0);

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
    <div className="app-shell">
      <header className="topbar">
        <div className="brand">
          <h1>Trelis</h1>
          <span className="principal">{principalName}</span>
        </div>
        <button type="button" onClick={onSignOut}>
          Sign out
        </button>
      </header>

      <main className="ask-main">
        <section className="conversation">
          {turns.length === 0 && (
            <p className="empty">Ask a question about the Documents you can read.</p>
          )}
          {turns.map((turn) => (
            <section className="turn" key={turn.id}>
              <h2 className="question">{turn.question}</h2>
              {turn.answer && (
                <div className="answer">
                  {segmentAnswer(turn.answer, turn.citations).map((segment, index) =>
                    segment.type === 'citation' ? (
                      <button
                        key={`${turn.id}-${index}`}
                        type="button"
                        className="citation"
                        aria-label={`Source ${segment.marker}`}
                        onClick={() =>
                          setSelectedSource({
                            marker: segment.marker,
                            chunkId: segment.chunkId,
                            documentId: segment.documentId,
                          })
                        }
                      >
                        {segment.text}
                      </button>
                    ) : (
                      <span key={`${turn.id}-${index}`}>{segment.text}</span>
                    ),
                  )}
                </div>
              )}
              {turn.status === 'streaming' && !turn.answer && (
                <p className="status">Searching…</p>
              )}
              {turn.status === 'error' && (
                <p className="error" role="alert">
                  {turn.error}
                </p>
              )}
              {turn.status === 'stopped' && <p className="status">Stopped.</p>}
            </section>
          ))}
        </section>

        <form className="ask-form" onSubmit={handleSubmit}>
          <label htmlFor="question">Question</label>
          <textarea
            id="question"
            rows={3}
            value={question}
            onChange={(event) => setQuestion(event.target.value)}
            placeholder="Ask about your Documents"
          />
          <div className="actions">
            <button type="submit" disabled={streaming || !question.trim()}>
              Ask
            </button>
            {streaming && (
              <button type="button" className="secondary" onClick={handleStop}>
                Stop
              </button>
            )}
          </div>
        </form>
      </main>

      {selectedSource && (
        <ChunkPanel
          apiKey={apiKey}
          source={selectedSource}
          onClose={() => setSelectedSource(null)}
          onUnauthorized={onUnauthorized}
        />
      )}
    </div>
  );
}
