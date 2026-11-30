import {
  lazy,
  Suspense,
  useEffect,
  useState,
  type ReactElement,
} from 'react';
import { Download } from 'lucide-react';

import { describeError, getDocumentFile, isUnauthorized } from '../api/client';
import { formatFileSize } from '../fileSize';
import {
  PREVIEW_MAX_BYTES,
  normalizeFileType,
  previewKind,
} from '../fileTypes';
import type { DocumentRow } from '../types';
import { useIsMobile } from '@/hooks/use-mobile';
import { FileTypeIcon } from './FileTypeIcon';
import { Button } from './ui/button';
import { LoadingSkeleton } from './ui/loading-skeleton';
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from './ui/sheet';

const MarkdownPreview = lazy(() => import('./preview/MarkdownPreview'));
const TextPreview = lazy(() => import('./preview/TextPreview'));
const PdfPreview = lazy(() => import('./preview/PdfPreview'));
const CsvPreview = lazy(() => import('./preview/CsvPreview'));
const DocxPreview = lazy(() => import('./preview/DocxPreview'));
const XlsxPreview = lazy(() => import('./preview/XlsxPreview'));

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
  onClose: () => void;
  onUnauthorized: () => void;
}

/**
 * DocumentPreview shows one Document's original Source File in a sheet,
 * rendered by type, with a Download action for every type. It fetches the
 * file only when the sheet opens, and never fetches a file over
 * PREVIEW_MAX_BYTES until Download is clicked.
 */
export function DocumentPreview({
  apiKey,
  document,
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

  function renderPreview(loaded: Blob): ReactElement | null {
    switch (kind) {
      case 'markdown':
        return <MarkdownPreview blob={loaded} />;
      case 'plain':
        return <TextPreview blob={loaded} />;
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
          {downloadError && (
            <p role="alert" className="text-sm text-destructive">
              {downloadError}
            </p>
          )}
        </SheetHeader>

        <div className="min-h-0 flex-1 overflow-y-auto px-4 pb-6">
          {error ? (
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
          ) : tooLarge ? (
            <p className="text-sm text-muted-foreground">
              This Source File is {formatFileSize(document.file_size)}, over the{' '}
              {formatFileSize(PREVIEW_MAX_BYTES)} preview limit. Download it to
              open it.
            </p>
          ) : kind === 'none' ? (
            <p className="text-sm text-muted-foreground">
              Preview isn&apos;t available for .
              {normalizeFileType(document.file_type)} files.
            </p>
          ) : loading ? (
            <PreviewLoading />
          ) : blob ? (
            <Suspense fallback={<PreviewLoading />}>
              {renderPreview(blob)}
            </Suspense>
          ) : null}
        </div>
      </SheetContent>
    </Sheet>
  );
}
