import { useState } from 'react';
import { Download } from 'lucide-react';

import { describeError, getDocumentFile, isUnauthorized } from '../api/client';
import { formatFileSize } from '../fileSize';
import type { ChunkHighlight, DocumentRow } from '../types';
import { DocumentView } from './DocumentView';
import { FileTypeIcon } from './FileTypeIcon';
import { SideSheet } from './SideSheet';
import { Button } from './ui/button';
import { SheetDescription, SheetHeader, SheetTitle } from './ui/sheet';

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

interface DocumentPreviewProps {
  apiKey: string;
  document: DocumentRow;
  /** highlight marks one Chunk and opens the tab its offsets fit. */
  highlight?: ChunkHighlight;
  onClose: () => void;
  onUnauthorized: () => void;
}

/**
 * DocumentPreview shows one Document in a sheet, with its file details and a
 * Download action around the DocumentView body. A caller keys it by Document
 * id, so state resets when another Document opens. Download reuses the Source
 * File DocumentView already fetched, and fetches one only when the view has
 * none, as for a type it cannot preview or a file over the preview limit.
 */
export function DocumentPreview({
  apiKey,
  document,
  highlight,
  onClose,
  onUnauthorized,
}: DocumentPreviewProps) {
  const [blob, setBlob] = useState<Blob | null>(null);
  const [downloadError, setDownloadError] = useState('');
  const [downloading, setDownloading] = useState(false);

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

  return (
    <SideSheet
      desktopWidthClass="w-full md:w-[min(56rem,90vw)] md:max-w-[min(56rem,90vw)]"
      onClose={onClose}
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
        <DocumentView
          apiKey={apiKey}
          document={document}
          highlight={highlight}
          onUnauthorized={onUnauthorized}
          onSourceFile={setBlob}
        />
      </div>
    </SideSheet>
  );
}