import { useEffect, useState } from 'react';

import {
  describeError,
  getChunk,
  getDocument,
  isNotFound,
  isUnauthorized,
} from '../api/client';
import type { Chunk, DocumentInfo, SelectedSource } from '../types';

interface ChunkPanelProps {
  apiKey: string;
  source: SelectedSource;
  onClose: () => void;
  onUnauthorized: () => void;
}

/**
 * ChunkPanel shows one cited Chunk with its Document metadata and leaves a
 * placeholder for the Figures that #106 will add.
 */
export function ChunkPanel({ apiKey, source, onClose, onUnauthorized }: ChunkPanelProps) {
  const [chunk, setChunk] = useState<Chunk | null>(null);
  const [sourceDocument, setSourceDocument] = useState<DocumentInfo | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    let cancelled = false;
    setChunk(null);
    setSourceDocument(null);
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
          <pre className="chunk-content">{chunk.content}</pre>
          {/* Figures of the Chunk: #106 */}
        </div>
      )}
    </aside>
  );
}
