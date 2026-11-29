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
import { useIsMobile } from '@/hooks/use-mobile';
import type { Chunk, DocumentInfo, SelectedSource } from '../types';
import { Button } from './ui/button';
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from './ui/sheet';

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
  const isMobile = useIsMobile();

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
    <Sheet open onOpenChange={(open) => !open && onClose()} modal={isMobile}>
      <SheetContent
        side={isMobile ? 'bottom' : 'right'}
        overlay={isMobile}
        showCloseButton={false}
        onInteractOutside={(event) => {
          if (!isMobile) event.preventDefault();
        }}
        onOpenAutoFocus={(event) => {
          if (!isMobile) event.preventDefault();
        }}
        onCloseAutoFocus={(event) => {
          if (!isMobile) event.preventDefault();
        }}
        className={
          isMobile ? 'max-h-[85vh]' : 'w-full md:w-(--source-panel-width) md:max-w-(--source-panel-width)'
        }
      >
        <SheetHeader className="flex-row items-center justify-between gap-3 border-b">
          <SheetTitle>Source {source.marker}</SheetTitle>
          <SheetDescription className="sr-only">
            The cited Chunk, its Document and its Figures.
          </SheetDescription>
          <Button variant="ghost" size="sm" onClick={onClose}>
            Close
          </Button>
        </SheetHeader>
        <div className="min-h-0 flex-1 overflow-y-auto px-4 pb-6">
          {loading && <p className="text-sm text-muted-foreground">Loading source…</p>}
          {error && (
            <p className="text-sm text-destructive" role="alert">
              {error}
            </p>
          )}
          {chunk && (
            <div className="space-y-3">
              <p className="font-medium">
                {sourceDocument
                  ? `${sourceDocument.title} (${sourceDocument.file_name})`
                  : 'Document details unavailable.'}
              </p>
              <p className="text-sm text-muted-foreground">Chunk {chunk.seq}</p>
              {chunk.context_header && (
                <p className="text-sm text-muted-foreground italic">{chunk.context_header}</p>
              )}
              <pre className="font-sans text-sm whitespace-pre-wrap break-words">
                {displayChunkText(chunk.content)}
              </pre>
              {figures.length > 0 && (
                <div className="flex flex-wrap gap-3 pt-2">
                  {figures.map((figure) => (
                    <figure className="max-w-full" key={figure.id}>
                      {figure.status === 'ready' && figure.url ? (
                        <img
                          className="max-h-64 max-w-full rounded-md border object-contain"
                          src={figure.url}
                          alt={figure.alt}
                        />
                      ) : figure.status === 'missing' ? (
                        <p className="text-sm text-muted-foreground italic">Figure not available</p>
                      ) : (
                        <p className="text-sm text-muted-foreground">Loading Figure…</p>
                      )}
                      {figure.alt && (
                        <figcaption className="mt-1 text-xs text-muted-foreground">
                          {figure.alt}
                        </figcaption>
                      )}
                    </figure>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      </SheetContent>
    </Sheet>
  );
}
