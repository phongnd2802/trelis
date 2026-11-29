import { useEffect, useState } from 'react';

import {
  describeError,
  getChunk,
  getDocument,
  getFigure,
  isNotFound,
  isUnauthorized,
} from '../api/client';
import { displayChunkText, figuresInChunk } from '../figures';
import type { Chunk, DocumentInfo, SelectedSource } from '../types';

interface ChunkPanelProps {
  apiKey: string;
  source: SelectedSource;
  onClose: () => void;
  onUnauthorized: () => void;
}

/** FigureView is one Figure of the cited Chunk and its loaded object URL. */
interface FigureView {
  id: string;
  alt: string;
  status: 'loading' | 'ready' | 'missing';
  url?: string;
}

/**
 * ChunkPanel shows one cited Chunk, its Document metadata and the Figures the
 * Chunk cites. A Figure is fetched with the API key and shown from an object
 * URL, never from a bucket URL; an <img src> cannot send the bearer key.
 */
export function ChunkPanel({ apiKey, source, onClose, onUnauthorized }: ChunkPanelProps) {
  const [chunk, setChunk] = useState<Chunk | null>(null);
  const [sourceDocument, setSourceDocument] = useState<DocumentInfo | null>(null);
  const [figures, setFigures] = useState<FigureView[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    let cancelled = false;
    setChunk(null);
    setSourceDocument(null);
    setFigures([]);
    setError('');
    setLoading(true);

    Promise.allSettled([
      getChunk(apiKey, source.chunkId),
      getDocument(apiKey, source.documentId),
    ]).then(([chunkResult, documentResult]) => {
      if (cancelled) return;

      const unauthorized = [chunkResult, documentResult].find(
        (result) => result.status === 'rejected' && isUnauthorized(result.reason),
      );
      if (unauthorized) {
        setLoading(false);
        onUnauthorized();
        return;
      }

      if (chunkResult.status === 'rejected') {
        setError(
          isNotFound(chunkResult.reason)
            ? 'Source not available.'
            : describeError(chunkResult.reason),
        );
      } else {
        setChunk(chunkResult.value);
      }

      if (documentResult.status === 'fulfilled') {
        setSourceDocument(documentResult.value);
      }

      setLoading(false);
    });

    return () => {
      cancelled = true;
    };
  }, [apiKey, source, onUnauthorized]);

  useEffect(() => {
    if (!chunk) {
      setFigures([]);
      return;
    }
    const cited = figuresInChunk(chunk.content);
    if (cited.length === 0) {
      setFigures([]);
      return;
    }

    let cancelled = false;
    let unauthorizedReported = false;
    const urls: string[] = [];
    setFigures(cited.map((figure) => ({ ...figure, status: 'loading' })));

    Promise.all(
      cited.map(async (figure): Promise<FigureView> => {
        try {
          const blob = await getFigure(apiKey, source.documentId, figure.id);
          if (cancelled) return { ...figure, status: 'missing' };
          const url = URL.createObjectURL(blob);
          urls.push(url);
          return { ...figure, status: 'ready', url };
        } catch (figureError) {
          if (isUnauthorized(figureError) && !cancelled && !unauthorizedReported) {
            unauthorizedReported = true;
            onUnauthorized();
          }
          return { ...figure, status: 'missing' };
        }
      }),
    ).then((views) => {
      if (!cancelled) setFigures(views);
    });

    return () => {
      cancelled = true;
      for (const url of urls) URL.revokeObjectURL(url);
    };
  }, [apiKey, chunk, onUnauthorized, source.documentId]);

  return (
    <aside className="chunk-panel" aria-label={`Source ${source.marker}`}>
      <header className="chunk-panel-header">
        <h2>Source {source.marker}</h2>
        <button type="button" onClick={onClose}>
          Close
        </button>
      </header>
      {loading && <p className="status">Loading source…</p>}
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
      {chunk && (
        <div className="chunk-body">
          <p className="document-title">
            {sourceDocument
              ? `${sourceDocument.title} (${sourceDocument.file_name})`
              : 'Document details unavailable.'}
          </p>
          <p className="chunk-seq">Chunk {chunk.seq}</p>
          {chunk.context_header && <p className="context-header">{chunk.context_header}</p>}
          <pre className="chunk-content">{displayChunkText(chunk.content)}</pre>
          {figures.length > 0 && (
            <div className="chunk-figures">
              {figures.map((figure) => (
                <figure className="chunk-figure" key={figure.id}>
                  {figure.status === 'ready' && figure.url ? (
                    <img src={figure.url} alt={figure.alt} />
                  ) : figure.status === 'missing' ? (
                    <p className="figure-unavailable">Figure not available</p>
                  ) : (
                    <p className="status">Loading Figure…</p>
                  )}
                  {figure.alt && <figcaption>{figure.alt}</figcaption>}
                </figure>
              ))}
            </div>
          )}
        </div>
      )}
    </aside>
  );
}
