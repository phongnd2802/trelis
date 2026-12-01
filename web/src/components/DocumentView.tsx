import {
  lazy,
  Suspense,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactElement,
} from 'react';

import {
  describeError,
  getDocumentFile,
  getDocumentMarkdown,
  isMarkdownNotStored,
  isUnauthorized,
} from '../api/client';
import { formatFileSize } from '../fileSize';
import {
  PREVIEW_MAX_BYTES,
  normalizeFileType,
  previewKind,
  type PreviewKind,
} from '../fileTypes';
import { runeRangeToUtf16, type Utf16Range } from '../highlight';
import type { ChunkHighlight, DocumentRow } from '../types';
import { Markdown } from './Markdown';
import { Button } from './ui/button';
import { LoadingSkeleton } from './ui/loading-skeleton';
import { ToggleGroup, ToggleGroupItem } from './ui/toggle-group';

const MarkdownPreview = lazy(() => import('./preview/MarkdownPreview'));
const TextPreview = lazy(() => import('./preview/TextPreview'));
const PdfPreview = lazy(() => import('./preview/PdfPreview'));
const CsvPreview = lazy(() => import('./preview/CsvPreview'));
const DocxPreview = lazy(() => import('./preview/DocxPreview'));
const XlsxPreview = lazy(() => import('./preview/XlsxPreview'));
const ImagePreview = lazy(() => import('./preview/ImagePreview'));

/** PreviewTab chooses the Source File or its parsed Markdown. */
type PreviewTab = 'source' | 'parsed';

/** sourceIsParsedMarkdown reports whether the Source File is its own parsed Markdown. */
function sourceIsParsedMarkdown(kind: PreviewKind): boolean {
  return kind === 'markdown' || kind === 'plain';
}

/**
 * initialTab opens a highlighted parsed Markdown on its Source File and every
 * other highlighted file on Parsed. Without a highlight it leaves the Source
 * File, as before.
 */
function initialTab(
  kind: PreviewKind,
  highlight?: ChunkHighlight,
): PreviewTab {
  return highlight && !sourceIsParsedMarkdown(kind) ? 'parsed' : 'source';
}

/** rangeIn returns highlight's UTF-16 range in text, or null when it does not fit. */
function rangeIn(
  text: string | null,
  highlight?: ChunkHighlight,
): Utf16Range | null {
  if (!highlight || text === null) return null;
  return runeRangeToUtf16(text, highlight);
}

const LOADING_LINES = ['h-5 w-40', 'h-3 w-full', 'h-3 w-5/6', 'h-3 w-2/3'];

/** PreviewLoading is the view's placeholder while a file or renderer loads. */
function PreviewLoading() {
  return (
    <LoadingSkeleton
      label="Loading preview…"
      className="space-y-3"
      lines={LOADING_LINES}
    />
  );
}

interface DocumentViewProps {
  apiKey: string;
  document: DocumentRow;
  /** highlight marks one Chunk and opens the tab its offsets fit. */
  highlight?: ChunkHighlight;
  onUnauthorized: () => void;
  /** onSourceFile receives each loaded Source File, so a shell can download it. */
  onSourceFile?: (blob: Blob) => void;
}

/**
 * DocumentView is a Document's Source File or parsed Markdown with an
 * Original | Parsed switch, rendered by type. It fetches the file only when it
 * mounts, never fetches a file over PREVIEW_MAX_BYTES until a shell downloads
 * it, and fetches the parsed Markdown the first time the Parsed tab is shown.
 * With a highlight it marks the cited Chunk in the text and keeps the loaded
 * file and Markdown when the highlight moves; when that cannot happen,
 * because the parsed Markdown was never stored or the offsets are stale, it
 * calls the Chunk out at the top of the Source File view.
 */
export function DocumentView({
  apiKey,
  document,
  highlight,
  onUnauthorized,
  onSourceFile,
}: DocumentViewProps) {
  const kind = previewKind(document.file_type);
  const tooLarge = document.file_size > PREVIEW_MAX_BYTES;
  const [blob, setBlob] = useState<Blob | null>(null);
  const [pdfUrl, setPdfUrl] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [attempt, setAttempt] = useState(0);
  const [tab, setTab] = useState<PreviewTab>(() =>
    initialTab(kind, highlight),
  );
  const [parsedText, setParsedText] = useState<string | null>(null);
  const [markdownNotStored, setMarkdownNotStored] = useState(false);
  const [parsedError, setParsedError] = useState('');
  const [sourceText, setSourceText] = useState<string | null>(null);
  const onSourceFileRef = useRef(onSourceFile);
  const onUnauthorizedRef = useRef(onUnauthorized);
  const hasHighlight = highlight !== undefined;

  useEffect(() => {
    onSourceFileRef.current = onSourceFile;
  }, [onSourceFile]);

  useEffect(() => {
    onUnauthorizedRef.current = onUnauthorized;
  }, [onUnauthorized]);

  useEffect(() => {
    setBlob(null);
    setPdfUrl(null);
    setError('');
    if (kind === 'none' || tooLarge) {
      setLoading(false);
      return;
    }

    let cancelled = false;
    let objectUrl: string | undefined;
    setLoading(true);

    getDocumentFile(apiKey, document.id)
      .then(
        (file) => {
          if (cancelled) return;
          if (kind === 'pdf') {
            objectUrl = URL.createObjectURL(
              new Blob([file], { type: 'application/pdf' }),
            );
            setPdfUrl(objectUrl);
          }
          setBlob(file);
          onSourceFileRef.current?.(file);
        },
        (err: unknown) => {
          if (cancelled) return;
          if (isUnauthorized(err)) {
            onUnauthorizedRef.current();
            return;
          }
          setError(describeError(err));
        },
      )
      .finally(() => {
        if (!cancelled) setLoading(false);
      });

    return () => {
      cancelled = true;
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [apiKey, document.id, kind, tooLarge, attempt]);

  useEffect(() => {
    if (!hasHighlight || !blob || !sourceIsParsedMarkdown(kind)) {
      return;
    }

    let cancelled = false;
    setSourceText(null);
    blob.text().then(
      (text) => {
        if (!cancelled) setSourceText(text);
      },
      () => {
        if (!cancelled) setSourceText(null);
      },
    );

    return () => {
      cancelled = true;
    };
  }, [blob, hasHighlight, kind]);

  useEffect(() => {
    if (
      tab !== 'parsed' ||
      parsedText !== null ||
      markdownNotStored ||
      parsedError
    ) {
      return;
    }

    let cancelled = false;
    getDocumentMarkdown(apiKey, document.id).then(
      (text) => {
        if (!cancelled) setParsedText(text);
      },
      (err: unknown) => {
        if (cancelled) return;
        if (isUnauthorized(err)) {
          onUnauthorizedRef.current();
          return;
        }
        if (isMarkdownNotStored(err)) {
          setMarkdownNotStored(true);
          if (hasHighlight && !sourceIsParsedMarkdown(kind)) setTab('source');
          return;
        }
        setParsedError(describeError(err));
      },
    );

    return () => {
      cancelled = true;
    };
  }, [
    apiKey,
    document.id,
    hasHighlight,
    kind,
    markdownNotStored,
    parsedError,
    parsedText,
    tab,
  ]);

  // A highlight that moves to another Chunk leaves the tab alone, except
  // when the open one cannot mark it: a Parsed view whose Markdown was never
  // stored falls back to the Source File, as it does when it first opens.
  useEffect(() => {
    if (!highlight) return;
    if (markdownNotStored && !sourceIsParsedMarkdown(kind)) setTab('source');
  }, [highlight, kind, markdownNotStored]);

  const [sourceRange, parsedRange] = useMemo(
    () => [rangeIn(sourceText, highlight), rangeIn(parsedText, highlight)],
    [highlight, parsedText, sourceText],
  );

  const parsedIsStale = parsedText !== null && parsedRange === null;
  const showCallout =
    highlight !== undefined &&
    (tab === 'parsed'
      ? !markdownNotStored && parsedIsStale
      : sourceIsParsedMarkdown(kind)
        ? sourceText !== null && sourceRange === null
        : markdownNotStored || parsedIsStale);

  function retryParsed() {
    setParsedError('');
  }

  function renderPreview(loaded: Blob): ReactElement | null {
    switch (kind) {
      case 'markdown':
        return (
          <MarkdownPreview
            blob={loaded}
            highlight={sourceRange ?? undefined}
          />
        );
      case 'plain':
        return (
          <TextPreview blob={loaded} highlight={sourceRange ?? undefined} />
        );
      case 'pdf':
        return pdfUrl ? (
          <PdfPreview url={pdfUrl} title={document.title} />
        ) : null;
      case 'csv':
        return <CsvPreview blob={loaded} />;
      case 'docx':
        return <DocxPreview blob={loaded} />;
      case 'xlsx':
        return <XlsxPreview blob={loaded} />;
      case 'image':
        return (
          <ImagePreview
            blob={loaded}
            fileType={document.file_type}
            title={document.title}
          />
        );
      case 'none':
        return null;
    }
  }

  function renderSourceFile(): ReactElement | null {
    if (error) {
      return (
        <div className="space-y-3">
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
          <Button
            variant="outline"
            size="sm"
            onClick={() => setAttempt((current) => current + 1)}
          >
            Retry
          </Button>
        </div>
      );
    }
    if (tooLarge) {
      return (
        <p className="text-sm text-muted-foreground">
          This Source File is {formatFileSize(document.file_size)}, over the{' '}
          {formatFileSize(PREVIEW_MAX_BYTES)} preview limit. Download it to
          open it.
        </p>
      );
    }
    if (kind === 'none') {
      return (
        <p className="text-sm text-muted-foreground">
          Preview isn&apos;t available for .
          {normalizeFileType(document.file_type)} files.
        </p>
      );
    }
    if (loading) return <PreviewLoading />;
    if (!blob) return null;
    return (
      <Suspense fallback={<PreviewLoading />}>{renderPreview(blob)}</Suspense>
    );
  }

  function renderParsed(): ReactElement {
    if (markdownNotStored) {
      return (
        <p className="text-sm text-muted-foreground">
          Parsed text isn&apos;t available for this Document (ingested before
          it was kept)
        </p>
      );
    }
    if (parsedError) {
      return (
        <div className="space-y-3">
          <p role="alert" className="text-sm text-destructive">
            {parsedError}
          </p>
          <Button variant="outline" size="sm" onClick={retryParsed}>
            Retry
          </Button>
        </div>
      );
    }
    if (parsedText === null) return <PreviewLoading />;
    return (
      <Markdown images={false} highlight={parsedRange ?? undefined}>
        {parsedText}
      </Markdown>
    );
  }

  return (
    <div className="space-y-4">
      <ToggleGroup
        type="single"
        value={tab}
        onValueChange={(value) => {
          if (value === 'source' || value === 'parsed') setTab(value);
        }}
        aria-label="View"
        variant="outline"
        size="sm"
      >
        <ToggleGroupItem value="source">Original</ToggleGroupItem>
        <ToggleGroupItem value="parsed">Parsed</ToggleGroupItem>
      </ToggleGroup>
      {showCallout && highlight && (
        <section className="rounded-md border bg-muted/50 p-3">
          <p className="text-sm font-medium">Cited Chunk</p>
          <div className="mt-2 text-sm text-muted-foreground">
            <Markdown
              images={false}
              className="prose-p:text-muted-foreground prose-li:text-muted-foreground"
            >
              {highlight.content}
            </Markdown>
          </div>
        </section>
      )}
      {tab === 'parsed' ? renderParsed() : renderSourceFile()}
    </div>
  );
}
