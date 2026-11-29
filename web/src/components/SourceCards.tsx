import { citationSource } from '../citations';
import {
  documentLabel,
  sourceErrorText,
  useSourceDocument,
  type SourceCache,
} from '../sources';
import type { Citation, OpenSource } from '../types';
import { Skeleton } from './ui/skeleton';

interface SourceCardsProps {
  citations: Citation[];
  sources: SourceCache;
  onOpenSource: OpenSource;
}

interface SourceCardProps {
  citation: Citation;
  sources: SourceCache;
  onOpenSource: OpenSource;
}

/** SourceCard is one cited source: its marker, Document title and file type. */
function SourceCard({ citation, sources, onOpenSource }: SourceCardProps) {
  const sourceDocument = useSourceDocument(sources, citation.document_id);
  const title = sourceDocument.data
    ? documentLabel(sourceDocument.data) || 'Document unavailable'
    : sourceDocument.error
      ? sourceErrorText(sourceDocument.error)
      : 'Document unavailable';

  return (
    <button
      type="button"
      data-slot="source-card"
      data-marker={citation.marker}
      className="flex min-w-40 max-w-64 shrink-0 flex-col items-start gap-1 rounded-lg border bg-card px-3 py-2 text-left text-card-foreground shadow-xs transition-colors hover:bg-accent hover:text-accent-foreground"
      onClick={(event) =>
        onOpenSource(citationSource(citation), event.currentTarget)
      }
    >
      <span className="flex w-full items-center gap-2">
        <span className="text-xs font-semibold text-muted-foreground">
          [{citation.marker}]
        </span>
        {sourceDocument.loading ? (
          <Skeleton className="h-4 w-24" />
        ) : (
          <span className="truncate text-sm font-medium">{title}</span>
        )}
      </span>
      {sourceDocument.data && (
        <span className="text-xs text-muted-foreground">
          {sourceDocument.data.file_type}
        </span>
      )}
    </button>
  );
}

/**
 * SourceCards lists each cited source once, in marker order, below the answer
 * and opens its source panel on a click.
 */
export function SourceCards({ citations, sources, onOpenSource }: SourceCardsProps) {
  const unique = [...new Map(citations.map((citation) => [citation.marker, citation])).values()];
  const ordered = unique.sort((left, right) => left.marker - right.marker);

  return (
    <div className="flex gap-2 overflow-x-auto pb-1" aria-label="Sources">
      {ordered.map((citation) => (
        <SourceCard
          key={citation.marker}
          citation={citation}
          sources={sources}
          onOpenSource={onOpenSource}
        />
      ))}
    </div>
  );
}
