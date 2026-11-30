import { displayChunkText } from '../figures';
import { previewText } from '../markdown';
import {
  documentLabel,
  sourceErrorText,
  useSourceChunk,
  useSourceDocument,
  type SourceCache,
} from '../sources';
import { useIsMobile } from '@/hooks/use-mobile';
import type { OpenSource, SelectedSource } from '../types';
import { Button } from './ui/button';
import { HoverCard, HoverCardContent, HoverCardTrigger } from './ui/hover-card';
import { Skeleton } from './ui/skeleton';

interface CitationChipProps {
  source: SelectedSource;
  label: string;
  sources: SourceCache;
  onOpenSource?: OpenSource;
  hoverPreview?: boolean;
}

/** CitationPreview is the hover card's loading, preview or unavailable state. */
function CitationPreview({
  source,
  sources,
}: Pick<CitationChipProps, 'source' | 'sources'>) {
  const chunk = useSourceChunk(sources, source.chunkId);
  const sourceDocument = useSourceDocument(sources, source.documentId);

  if (chunk.loading || sourceDocument.loading) {
    return (
      <div className="space-y-2">
        <Skeleton className="h-4 w-32" />
        <Skeleton className="h-3 w-14" />
        <Skeleton className="h-12 w-full" />
      </div>
    );
  }

  if (chunk.error || !chunk.data) {
    return (
      <p className="text-sm text-muted-foreground">{sourceErrorText(chunk.error)}</p>
    );
  }

  return (
    <div className="space-y-2">
      <div>
        <p className="text-sm font-medium">
          {sourceDocument.data ? documentLabel(sourceDocument.data) : 'Document unavailable'}
        </p>
        {sourceDocument.data && (
          <p className="text-xs text-muted-foreground">
            {sourceDocument.data.file_type}
          </p>
        )}
      </div>
      <p className="text-sm text-muted-foreground">
        {previewText(displayChunkText(chunk.data.content))}
      </p>
    </div>
  );
}

/**
 * CitationChip is one cited marker: a button that opens the source panel, with
 * a hover preview of the cited Document and Chunk.
 */
export function CitationChip({
  source,
  label,
  sources,
  onOpenSource,
  hoverPreview = true,
}: CitationChipProps) {
  const isMobile = useIsMobile();
  const chip = (
    <Button
      type="button"
      variant="outline"
      size="xs"
      className="mx-0.5 h-6 px-1.5 align-baseline font-normal"
      aria-label={`Source ${source.marker}`}
      onClick={(event) => onOpenSource?.(source, event.currentTarget)}
    >
      {label}
    </Button>
  );

  if (isMobile || !hoverPreview) return chip;

  return (
    <HoverCard openDelay={200} closeDelay={100}>
      <HoverCardTrigger asChild>{chip}</HoverCardTrigger>
      <HoverCardContent align="start" className="w-80">
        <CitationPreview source={source} sources={sources} />
      </HoverCardContent>
    </HoverCard>
  );
}
