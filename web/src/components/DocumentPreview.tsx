import {
  lazy,
  Suspense,
  useEffect,
  useMemo,
  useState,
  type ReactElement,
} from 'react';
import { Download } from 'lucide-react';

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
import { useIsMobile } from '@/hooks/use-mobile';
import { FileTypeIcon } from './FileTypeIcon';
import { Markdown } from './Markdown';
import { Button } from './ui/button';
import { LoadingSkeleton } from './ui/loading-skeleton';
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from './ui/sheet';
import { ToggleGroup, ToggleGroupItem } from './ui/toggle-group';

const MarkdownPreview = lazy(() => import('./preview/MarkdownPreview'));
const TextPreview = lazy(() => import('./preview/TextPreview'));
const PdfPreview = lazy(() => import('./preview/PdfPreview'));
const CsvPreview = lazy(() => import('./preview/CsvPreview'));
const DocxPreview = lazy(() => import('./preview/DocxPreview'));
const XlsxPreview = lazy(() => import('./preview/XlsxPreview'));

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

/** saveBlob saves a Blob under fileName through a temporary object URL. */
function saveBlob(blob: Blob, fileName: string): void {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = fileName;
  document.body.append(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

const LOADING_LINES = ['h-5 w-40', 'h-3 w-full', 'h-3 w-5/6', 'h-3 w-2/3'];

/** PreviewLoading is the sheet's placeholder while a file or renderer loads. */
function PreviewLoading() {
  return (
    <LoadingSkeleton
      label="Loading preview…"
      className="space-y-3"
      lines={LOADING_LINES}
    />
  );
}

interface DocumentPreviewProps {
  apiKey: string;
  document: DocumentRow;
  /** highlight marks one Chunk and opens the tab its offsets fit. */
  highlight?: ChunkHighlight;
  onClose: () => void;
  onUnauthorized: () => void;
}

/**
 * DocumentPreview shows one Document's Source File or its parsed Markdown in
 * a sheet, rendered by type, with a Download action for every type. A caller
 * keys it by Document id, so state resets when another Document opens. It
 * fetches the file only when the sheet opens, never fetches a file over
 * PREVIEW_MAX_BYTES until Download is clicked, and fetches the parsed
 * Markdown the first time the Parsed tab is shown. With a highlight it marks
 * the cited Chunk in the text; when that cannot happen, because the parsed
 * Markdown was never stored or the offsets are stale, it calls the Chunk out
 * at the top of the Source File view.
 */
export function DocumentPreview({
  apiKey,
  document,
  highlight,
  onClose,
  onUnauthorized,
}: DocumentPreviewProps) {
  const kind = previewKind(document.file_type);
  const tooLarge = document.file_size > PREVIEW_MAX_BYTES;
  const [blob, setBlob] = useState<Blob | null>(null);
  const [pdfUrl, setPdfUrl] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [downloadError, setDownloadError] = useState('');
  const [downloading, setDownloading] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [tab, setTab] = useState<PreviewTab>(() =>
    initialTab(kind, highlight),
  );
  const [parsedText, setParsedText] = useState<string | null>(null);
  const [markdownNotStored, setMarkdownNotStored] = useState(false);
  const [parsedError, setParsedError] = useState('');
  const [sourceText, setSourceText] = useState<string | null>(null);
  const isMobile = useIsMobile();

  useEffect(() => {
    setBlob(null);
    setPdfUrl(null);
    setError('');
    setDownloadError('');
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
        },
        (err: unknown) => {
          if (cancelled) return;
          if (isUnauthorized(err)) {
            onUnauthorized();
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
  }, [apiKey, document.id, kind, tooLarge, onUnauthorized, attempt]);

  useEffect(() => {
    setSourceText(null);
    if (!highlight || !blob || !sourceIsParsedMarkdown(kind)) {
      return;
    }

    let cancelled = false;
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
  }, [blob, highlight, kind]);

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
          onUnauthorized();
          return;
        }
        if (isMarkdownNotStored(err)) {
          setMarkdownNotStored(true);
          if (highlight && !sourceIsParsedMarkdown(kind)) setTab('source');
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
    highlight,
    kind,
    markdownNotStored,
    onUnauthorized,
    parsedError,
    parsedText,
    tab,
  ]);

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

  async function handleDownload() {
    setDownloading(true);
    setDownloadError('');
    try {
      const file = blob ?? (await getDocumentFile(apiKey, document.id));
      saveBlob(file, document.file_name);
    } catch (err) {
      if (isUnauthorized(err)) {
        onUnauthorized();
        return;
      }
      setDownloadError(describeError(err));
    } finally {
      setDownloading(false);
    }
  }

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
          isMobile
            ? 'max-h-[85vh]'
            : 'w-full md:w-[min(56rem,90vw)] md:max-w-[min(56rem,90vw)]'
        }
      >
        <SheetHeader className="gap-1 border-b">
          <div className="flex flex-col gap-3 md:flex-row md:items-start md:justify-between">
            <div className="min-w-0 flex-1">
              <SheetTitle className="flex min-w-0 items-center gap-2">
                <FileTypeIcon fileType={document.file_type} />
                <span className="truncate">{document.title}</span>
              </SheetTitle>
              <SheetDescription className="mt-1 break-words">
                {document.file_name} · {document.file_type.toUpperCase()} ·{' '}
                {formatFileSize(document.file_size)}
              </SheetDescription>
            </div>
            <div className="flex shrink-0 items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                disabled={downloading}
                onClick={() => {
                  void handleDownload();
                }}
              >
                <Download />
                Download
              </Button>
              <Button variant="ghost" size="sm" onClick={onClose}>
                Close
              </Button>
            </div>
          </div>
          <div className="mt-1">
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
          </div>
          {downloadError && (
            <p role="alert" className="text-sm text-destructive">
              {downloadError}
            </p>
          )}
        </SheetHeader>

        <div className="min-h-0 flex-1 overflow-y-auto px-4 pb-6">
          {showCallout && highlight && (
            <section className="mb-4 rounded-md border bg-muted/50 p-3">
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
      </SheetContent>
    </Sheet>
  );
}
