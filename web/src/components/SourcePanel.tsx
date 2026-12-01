import { useEffect, useMemo, useRef, useState } from 'react';
import { ChevronLeft, ChevronRight } from 'lucide-react';

import { getFigure, isUnauthorized } from '../api/client';
import { figuresInChunk } from '../figures';
import { pageLabel } from '../pdfHighlight';
import {
  documentHeading,
  sourceErrorText,
  useSourceChunk,
  useSourceDocument,
  type SourceCache,
} from '../sources';
import type { Chunk, SelectedSource, SourceRef } from '../types';
import { DocumentView } from './DocumentView';
import { FileTypeIcon } from './FileTypeIcon';
import { SideSheet } from './SideSheet';
import { Button } from './ui/button';
import { LoadingSkeleton } from './ui/loading-skeleton';
import {
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from './ui/sheet';

/** FigureView is one Figure of the cited Chunk and its loaded object URL. */
interface FigureView {
  id: string;
  alt: string;
  status: 'loading' | 'ready' | 'missing';
  url?: string;
}

interface SourcePanelProps {
  apiKey: string;
  source: SelectedSource;
  sources: SourceCache;
  /** onSelectSource shows another cited Chunk of the same Document. */
  onSelectSource: (source: SelectedSource) => void;
  onClose: () => void;
  onUnauthorized: () => void;
}

/**
 * SourcePanel shows one cited Chunk of an answer as the Document's preview:
 * the Document title, its Figures and a DocumentView that marks the Chunk.
 * Its caller keys it by Document id, so the panel only ever shows one
 * Document; Prev and Next move through that Document's other cited Chunks in
 * marker order. A Figure is fetched with the API key and shown from an object
 * URL, never from a bucket URL; an <img src> cannot send the bearer key.
 */
export function SourcePanel({
  apiKey,
  source,
  sources,
  onSelectSource,
  onClose,
  onUnauthorized,
}: SourcePanelProps) {
  const chunk = useSourceChunk(sources, source.chunkId);
  const sourceDocument = useSourceDocument(sources, source.documentId);
  const [figures, setFigures] = useState<FigureView[]>([]);
  const [lastChunk, setLastChunk] = useState<Chunk | null>(null);
  const onUnauthorizedRef = useRef(onUnauthorized);
  const currentChunk = chunk.data ?? lastChunk;
  const pages = pageLabel(currentChunk?.pages);

  useEffect(() => {
    onUnauthorizedRef.current = onUnauthorized;
  }, [onUnauthorized]);

  useEffect(() => {
    if (chunk.data) setLastChunk(chunk.data);
  }, [chunk.data]);

  useEffect(() => {
    if (!currentChunk) {
      setFigures([]);
      return;
    }
    const cited = figuresInChunk(currentChunk.content);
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
            onUnauthorizedRef.current();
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
  }, [apiKey, currentChunk, source.documentId]);

  const highlight = useMemo(
    () =>
      currentChunk
        ? {
            start: currentChunk.start_offset,
            end: currentChunk.end_offset,
            content: currentChunk.content,
            pages: currentChunk.pages,
          }
        : undefined,
    [currentChunk],
  );

  const index = source.siblings.findIndex(
    (sibling) => sibling.marker === source.marker,
  );
  const previous = index > 0 ? source.siblings[index - 1] : null;
  const next =
    index >= 0 && index < source.siblings.length - 1
      ? source.siblings[index + 1]
      : null;

  function select(sibling: SourceRef) {
    onSelectSource({ ...sibling, siblings: source.siblings });
  }

  function renderDocument() {
    if (chunk.error) return null;
    if (sourceDocument.loading) {
      return (
        <LoadingSkeleton label="Loading Document…" lines={['h-4 w-40']} />
      );
    }
    if (sourceDocument.error && !isUnauthorized(sourceDocument.error)) {
      return (
        <p role="alert" className="text-sm text-destructive">
          {sourceErrorText(sourceDocument.error)}
        </p>
      );
    }
    if (!sourceDocument.data) {
      return (
        <p className="text-sm text-muted-foreground">
          Document details unavailable.
        </p>
      );
    }
    if (!currentChunk) return null;
    return (
      <DocumentView
        apiKey={apiKey}
        document={sourceDocument.data}
        highlight={highlight}
        onUnauthorized={onUnauthorized}
      />
    );
  }

  return (
    <SideSheet
      desktopWidthClass="w-full md:w-(--source-panel-width) md:max-w-(--source-panel-width)"
      onClose={onClose}
    >
      <SheetHeader className="flex-row items-center justify-between gap-3 border-b">
        <SheetTitle
          aria-label={`Source ${source.marker}`}
          className="flex min-w-0 flex-1 items-center gap-2"
        >
          <span
            aria-hidden="true"
            className="shrink-0 text-sm text-muted-foreground"
          >
            [{source.marker}]
          </span>
          {sourceDocument.data && (
            <>
              <FileTypeIcon fileType={sourceDocument.data.file_type} />
              <span className="truncate">
                {documentHeading(sourceDocument.data)}
              </span>
              {pages && (
                <span className="shrink-0 text-xs font-normal text-muted-foreground">
                  {pages}
                </span>
              )}
            </>
          )}
        </SheetTitle>
        <SheetDescription className="sr-only">
          The Document preview with the cited Chunk highlighted, its Figures
          and the answer&apos;s other cited Chunks of the same Document.
        </SheetDescription>
        <div className="flex shrink-0 items-center gap-1">
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label="Previous source"
            disabled={!previous}
            onClick={() => {
              if (previous) select(previous);
            }}
          >
            <ChevronLeft />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label="Next source"
            disabled={!next}
            onClick={() => {
              if (next) select(next);
            }}
          >
            <ChevronRight />
          </Button>
          <Button type="button" variant="ghost" size="sm" onClick={onClose}>
            Close
          </Button>
        </div>
      </SheetHeader>
      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-4 pb-6">
        {chunk.loading && !currentChunk && (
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
        {currentChunk && figures.length > 0 && (
          <div className="flex flex-wrap gap-3">
            {figures.map((figure) => (
              <figure className="max-w-full" key={figure.id}>
                {figure.status === 'ready' && figure.url ? (
                  <img
                    className="max-h-64 max-w-full rounded-md border object-contain"
                    src={figure.url}
                    alt={figure.alt}
                  />
                ) : figure.status === 'missing' ? (
                  <p className="text-sm text-muted-foreground italic">
                    Figure not available
                  </p>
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
        {renderDocument()}
      </div>
    </SideSheet>
  );
}
