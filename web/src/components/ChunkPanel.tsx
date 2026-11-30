import { useEffect, useState } from 'react';

import { getFigure, isUnauthorized } from '../api/client';
import { displayChunkText, figuresInChunk } from '../figures';
import {
  documentLabel,
  sourceErrorText,
  useSourceChunk,
  useSourceDocument,
  type SourceCache,
} from '../sources';
import { useIsMobile } from '@/hooks/use-mobile';
import type { DocumentInfo, SelectedSource } from '../types';
import { Markdown } from './Markdown';
import { Button } from './ui/button';
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from './ui/sheet';
import { LoadingSkeleton } from './ui/loading-skeleton';

interface ChunkPanelProps {
  apiKey: string;
  source: SelectedSource;
  sources: SourceCache;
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

/** documentHeading is a Document's title, with its file name when they differ. */
function documentHeading(document: DocumentInfo): string {
  const label = documentLabel(document);
  return label === document.file_name ? label : `${label} (${document.file_name})`;
}

/**
 * ChunkPanel shows one cited Chunk, its Document metadata and the Figures the
 * Chunk cites. The Chunk's Markdown is rendered without raw HTML, and a Figure
 * is fetched with the API key and shown from an object URL, never from a
 * bucket URL; an <img src> cannot send the bearer key.
 */
export function ChunkPanel({
  apiKey,
  source,
  sources,
  onClose,
  onUnauthorized,
}: ChunkPanelProps) {
  const chunk = useSourceChunk(sources, source.chunkId);
  const sourceDocument = useSourceDocument(sources, source.documentId);
  const [figures, setFigures] = useState<FigureView[]>([]);
  const isMobile = useIsMobile();

  useEffect(() => {
    if (!chunk.data) {
      setFigures([]);
      return;
    }
    const cited = figuresInChunk(chunk.data.content);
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
  }, [apiKey, chunk.data, onUnauthorized, source.documentId]);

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
          {chunk.loading && (
            <LoadingSkeleton
              label="Loading source…"
              className="space-y-3"
              lines={[
                'h-5 w-48',
                'h-3 w-16',
                'h-3 w-full',
                'h-3 w-5/6',
                'h-3 w-2/3',
              ]}
            />
          )}
          {chunk.error && !isUnauthorized(chunk.error) ? (
            <p className="text-sm text-destructive" role="alert">
              {sourceErrorText(chunk.error)}
            </p>
          ) : null}
          {chunk.data && (
            <div className="space-y-3">
              <div className="font-medium">
                {sourceDocument.data ? (
                  documentHeading(sourceDocument.data)
                ) : sourceDocument.loading ? (
                  <LoadingSkeleton
                    label="Loading Document…"
                    lines={['h-4 w-40']}
                  />
                ) : (
                  'Document details unavailable.'
                )}
              </div>
              <p className="text-sm text-muted-foreground">Chunk {chunk.data.seq}</p>
              {chunk.data.context_header && (
                <p className="text-sm text-muted-foreground italic">
                  {chunk.data.context_header}
                </p>
              )}
              <Markdown sources={sources}>
                {displayChunkText(chunk.data.content)}
              </Markdown>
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
                        <LoadingSkeleton
                          label="Loading Figure…"
                          lines={['h-24 w-40']}
                        />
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
