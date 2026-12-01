import { useEffect, useState } from 'react';

import { describeError, getChunk, getDocument, isNotFound, isUnauthorized } from './api/client';
import type { Chunk, DocumentInfo, DocumentRow } from './types';

/**
 * SourceCache is the Ask screen's one request per Document or Chunk id, shared
 * by source cards, hover previews and the source panel.
 */
export interface SourceCache {
  /** document loads a Document by id. */
  document(documentId: string): Promise<DocumentRow>;
  /** chunk loads a Chunk by id. */
  chunk(chunkId: string): Promise<Chunk>;
}

/**
 * createSourceCache returns a cache that keeps each successful request for
 * the life of the screen, evicts a rejected one so it can be retried, and
 * reports the first 401 to onUnauthorized.
 */
export function createSourceCache(
  apiKey: string,
  onUnauthorized: () => void,
): SourceCache {
  const documents = new Map<string, Promise<DocumentRow>>();
  const chunks = new Map<string, Promise<Chunk>>();
  let unauthorizedReported = false;

  function remember<T>(
    known: Map<string, Promise<T>>,
    id: string,
    request: () => Promise<T>,
  ): Promise<T> {
    const cached = known.get(id);
    if (cached) return cached;

    const pending = request().catch((error: unknown) => {
      known.delete(id);
      if (isUnauthorized(error) && !unauthorizedReported) {
        unauthorizedReported = true;
        onUnauthorized();
      }
      throw error;
    });
    known.set(id, pending);
    return pending;
  }

  return {
    document: (documentId) =>
      remember(documents, documentId, () => getDocument(apiKey, documentId)),
    chunk: (chunkId) => remember(chunks, chunkId, () => getChunk(apiKey, chunkId)),
  };
}

/**
 * useSources keeps one SourceCache for the life of the Ask screen, so opening
 * a panel after a card or preview has loaded it makes no second request.
 */
export function useSources(apiKey: string, onUnauthorized: () => void): SourceCache {
  const [cache] = useState(() => createSourceCache(apiKey, onUnauthorized));
  return cache;
}

/** documentLabel is a Document's title, falling back to its file name. */
export function documentLabel(document: DocumentInfo): string {
  return document.title || document.file_name;
}

/** documentHeading is a Document's title, with its file name when they differ. */
export function documentHeading(document: DocumentInfo): string {
  const label = documentLabel(document);
  return label === document.file_name ? label : `${label} (${document.file_name})`;
}

/** sourceErrorText is the message to show for a failed source request. */
export function sourceErrorText(error: unknown): string {
  return isNotFound(error) ? 'Source not available.' : describeError(error);
}

/** SourceResource is the state of one value the cache is loading. */
export interface SourceResource<T> {
  data: T | null;
  error: unknown;
  loading: boolean;
}

interface IdentifiedResource<T> {
  id: string;
  resource: SourceResource<T>;
}

function useSourceResource<T>(
  sources: SourceCache,
  id: string,
  load: (sources: SourceCache, id: string) => Promise<T>,
): SourceResource<T> {
  const [state, setState] = useState<IdentifiedResource<T>>({
    id,
    resource: { data: null, error: undefined, loading: true },
  });

  useEffect(() => {
    let cancelled = false;

    load(sources, id).then(
      (data) => {
        if (!cancelled) {
          setState({
            id,
            resource: { data: data ?? null, error: undefined, loading: false },
          });
        }
      },
      (error: unknown) => {
        if (!cancelled) {
          setState({ id, resource: { data: null, error, loading: false } });
        }
      },
    );

    return () => {
      cancelled = true;
    };
  }, [sources, id, load]);

  if (state.id !== id) {
    return { data: null, error: undefined, loading: true };
  }
  return state.resource;
}

// loadDocument gives the effect a stable function to depend on.
function loadDocument(sources: SourceCache, id: string): Promise<DocumentRow> {
  return sources.document(id);
}

// loadChunk gives the effect a stable function to depend on.
function loadChunk(sources: SourceCache, id: string): Promise<Chunk> {
  return sources.chunk(id);
}

/** useSourceDocument loads one Document through the cache. */
export function useSourceDocument(
  sources: SourceCache,
  documentId: string,
): SourceResource<DocumentRow> {
  return useSourceResource(sources, documentId, loadDocument);
}

/** useSourceChunk loads one Chunk through the cache. */
export function useSourceChunk(
  sources: SourceCache,
  chunkId: string,
): SourceResource<Chunk> {
  return useSourceResource(sources, chunkId, loadChunk);
}
