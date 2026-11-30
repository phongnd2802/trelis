import { useCallback, useEffect, useRef, useState } from 'react';
import { Trash2, Upload } from 'lucide-react';

import {
  deleteDocument,
  describeError,
  isAbortError,
  isUnauthorized,
  listDocuments,
  streamIngestEvents,
} from '../api/client';
import { formatFileSize } from '../fileSize';
import type { PageChange } from '../hooks/useRoute';
import { cn } from '../lib/utils';
import { pageCount } from '../pagination';
import type {
  DocumentRow,
  IngestEvent,
  ParseStatus,
  Principal,
} from '../types';
import { DocumentPreview } from './DocumentPreview';
import { DocumentsPager } from './DocumentsPager';
import { FileTypeIcon } from './FileTypeIcon';
import { UploadDialog } from './UploadDialog';
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from './ui/alert-dialog';
import { Badge } from './ui/badge';
import { Button } from './ui/button';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from './ui/table';

const PAGE_SIZE = 20;

const STATUS: Record<
  ParseStatus,
  { label: string; variant: 'default' | 'secondary' | 'destructive' | 'outline' }
> = {
  pending: { label: 'Pending', variant: 'outline' },
  processing: { label: 'Processing', variant: 'secondary' },
  completed: { label: 'Completed', variant: 'default' },
  failed: { label: 'Failed', variant: 'destructive' },
};

function parseErrorFrom(event: IngestEvent): string | undefined {
  const reason = event.detail?.reason;
  return typeof reason === 'string' ? reason : undefined;
}

function applyIngestEvent(
  document: DocumentRow,
  event: IngestEvent,
): DocumentRow {
  switch (event.type) {
    case 'parse_started':
      return { ...document, parse_status: 'processing' };
    case 'completed':
      return { ...document, parse_status: 'completed', parse_error: undefined };
    case 'failed':
      return {
        ...document,
        parse_status: 'failed',
        parse_error: parseErrorFrom(event) ?? 'Ingest failed',
      };
    default:
      return document;
  }
}

/** formatUploaded renders a Document's creation date in the local short form. */
function formatUploaded(createdAt: string): string {
  return new Date(createdAt).toLocaleDateString();
}

interface DocumentFacts {
  type: string;
  size: string;
  uploaded: string;
  owner: string;
}

/** documentFacts is the table text for a Document's type, size, date and owner. */
function documentFacts(document: DocumentRow): DocumentFacts {
  return {
    type: document.file_type,
    size: formatFileSize(document.file_size),
    uploaded: formatUploaded(document.created_at),
    owner: document.owned ? 'You' : 'Shared with you',
  };
}

interface DocumentsPageProps {
  apiKey: string;
  principal: Principal;
  active: boolean;
  page: number;
  onPageChange: PageChange;
  onUnauthorized: () => void;
}

/**
 * DocumentsPage lists one page of the Documents the caller can read, uploads a
 * Source File with an Access List, follows its ingest, and deletes owned
 * Documents after confirming.
 */
export function DocumentsPage({
  apiKey,
  principal,
  active,
  page,
  onPageChange,
  onUnauthorized,
}: DocumentsPageProps) {
  const [documents, setDocuments] = useState<DocumentRow[]>([]);
  const [total, setTotal] = useState(0);
  const [shownPage, setShownPage] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [uploadOpen, setUploadOpen] = useState(false);
  const [deleting, setDeleting] = useState<DocumentRow | null>(null);
  const [previewing, setPreviewing] = useState<DocumentRow | null>(null);
  const [highlighted, setHighlighted] = useState<string | null>(null);
  const [eventsByDocument, setEventsByDocument] = useState<
    Record<string, IngestEvent[]>
  >({});
  const pageRef = useRef(page);
  const eventsRef = useRef(eventsByDocument);
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const followers = useRef(new Map<string, AbortController>());
  const rowRefs = useRef(new Map<string, HTMLTableRowElement>());

  const reportFailure = useCallback(
    (err: unknown, message?: string) => {
      if (isUnauthorized(err)) {
        onUnauthorized();
        return;
      }
      setError(message ?? describeError(err));
    },
    [onUnauthorized],
  );

  function insertDocument(document: DocumentRow) {
    setDocuments((current) =>
      current.some((row) => row.id === document.id)
        ? current
        : [document, ...current],
    );
  }

  const withRecordedEvents = useCallback(
    (rows: DocumentRow[]) =>
      rows.map((row) =>
        (eventsRef.current[row.id] ?? []).reduce(applyIngestEvent, row),
      ),
    [],
  );

  useEffect(() => {
    pageRef.current = page;
    eventsRef.current = eventsByDocument;
  });

  useEffect(() => {
    if (active) return;
    setUploadOpen(false);
    setDeleting(null);
    setPreviewing(null);
  }, [active]);

  useEffect(() => {
    if (!active) {
      setLoading(false);
      return;
    }
    if (shownPage === page) {
      setLoading(false);
      return;
    }

    let cancelled = false;
    setLoading(true);
    setError('');

    listDocuments(apiKey, page, PAGE_SIZE).then(
      (result) => {
        if (cancelled) return;
        const last = pageCount(result.total, PAGE_SIZE);
        if (page > last) {
          setTotal(result.total);
          onPageChange(last, { replace: true });
          return;
        }
        if (shownPage !== 0 && scrollRef.current) {
          scrollRef.current.scrollTop = 0;
        }
        setDocuments(withRecordedEvents(result.documents));
        setTotal(result.total);
        setShownPage(page);
      },
      (err: unknown) => {
        if (cancelled) return;
        reportFailure(err);
        if (!isUnauthorized(err)) {
          onPageChange(shownPage || 1, { replace: true });
        }
      },
    ).finally(() => {
      if (!cancelled) setLoading(false);
    });

    return () => {
      cancelled = true;
    };
  }, [
    active,
    apiKey,
    page,
    shownPage,
    reportFailure,
    onPageChange,
    withRecordedEvents,
  ]);

  useEffect(() => {
    const running = followers.current;
    return () => {
      for (const controller of running.values()) controller.abort();
    };
  }, []);

  useEffect(() => {
    if (!highlighted) return;
    const node = rowRefs.current.get(highlighted);
    node?.scrollIntoView?.({ block: 'nearest' });
    const timer = setTimeout(() => setHighlighted(null), 5000);
    return () => clearTimeout(timer);
  }, [highlighted]);

  const follow = useCallback(
    (document: DocumentRow) => {
      followers.current.get(document.id)?.abort();
      const controller = new AbortController();
      followers.current.set(document.id, controller);
      setEventsByDocument((current) => ({ ...current, [document.id]: [] }));

      void streamIngestEvents(
        apiKey,
        document.id,
        (event) => {
          setEventsByDocument((current) => ({
            ...current,
            [document.id]: [...(current[document.id] ?? []), event],
          }));
          setDocuments((current) =>
            current.map((row) =>
              row.id === document.id ? applyIngestEvent(row, event) : row,
            ),
          );
        },
        controller.signal,
      )
        .catch((err: unknown) => {
          if (isAbortError(err)) return;
          if (followers.current.get(document.id) !== controller) return;
          reportFailure(err);
        })
        .finally(() => {
          if (followers.current.get(document.id) === controller) {
            followers.current.delete(document.id);
          }
        });
    },
    [apiKey, reportFailure],
  );

  async function reloadPage() {
    const requested = pageRef.current;
    const result = await listDocuments(apiKey, requested, PAGE_SIZE);
    if (pageRef.current !== requested) return;

    setTotal(result.total);
    if (result.documents.length === 0 && requested > 1) {
      onPageChange(requested - 1, { replace: true });
      return;
    }
    setDocuments(withRecordedEvents(result.documents));
  }

  async function confirmDelete() {
    if (!deleting) return;
    const target = deleting;
    setError('');
    try {
      await deleteDocument(apiKey, target.id);
    } catch (err) {
      reportFailure(err);
      return;
    }

    followers.current.get(target.id)?.abort();
    followers.current.delete(target.id);
    setEventsByDocument((current) => {
      const next = { ...current };
      delete next[target.id];
      return next;
    });
    setDocuments((current) => current.filter((document) => document.id !== target.id));
    setTotal((current) => Math.max(0, current - 1));
    setDeleting(null);

    try {
      await reloadPage();
    } catch (err) {
      reportFailure(err, 'Could not refresh the list.');
    }
  }

  function handleUploaded(document: DocumentRow) {
    if (page === 1) {
      insertDocument(document);
      setTotal((current) => current + 1);
    } else {
      onPageChange(1);
    }
    follow(document);
  }

  function revealDocument(document: DocumentRow) {
    setUploadOpen(false);
    insertDocument(document);
    setHighlighted(document.id);
  }

  return (
    <>
      <div className="flex min-h-0 flex-1 flex-col">
        <header className="flex flex-wrap items-center justify-between gap-3 border-b px-4 py-4 md:px-6">
          <div className="min-w-0 space-y-0.5">
            <h2 className="text-xl font-semibold">Documents</h2>
            <p className="text-sm text-muted-foreground">
              {total} {total === 1 ? 'Document' : 'Documents'}
            </p>
          </div>
          <Button onClick={() => setUploadOpen(true)}>
            <Upload />
            Upload
          </Button>
        </header>

        <div
          ref={scrollRef}
          className="min-h-0 flex-1 overflow-y-auto px-4 py-4 md:px-6"
        >
          {loading && shownPage === 0 && documents.length === 0 ? (
            <p className="text-sm text-muted-foreground">Loading Documents…</p>
          ) : null}
          {documents.length === 0 && shownPage > 0 && total === 0 && !error ? (
            <p className="text-sm text-muted-foreground">
              No Documents yet. Upload one to start.
            </p>
          ) : null}
          {documents.length > 0 ? (
            <>
              <Table className="table-fixed">
                <TableHeader>
                  <TableRow>
                    <TableHead className="w-[52%] md:w-[38%]">Title</TableHead>
                    <TableHead className="w-28">Status</TableHead>
                    <TableHead className="hidden w-20 md:table-cell">Type</TableHead>
                    <TableHead className="hidden w-24 md:table-cell">Size</TableHead>
                    <TableHead className="hidden w-28 md:table-cell">
                      Uploaded
                    </TableHead>
                    <TableHead className="hidden w-36 md:table-cell">Owner</TableHead>
                    <TableHead className="w-12">
                      <span className="sr-only">Actions</span>
                    </TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {documents.map((document) => {
                    const facts = documentFacts(document);
                    return (
                      <TableRow
                        key={document.id}
                        ref={(node) => {
                          if (node) rowRefs.current.set(document.id, node);
                          else rowRefs.current.delete(document.id);
                        }}
                        data-document-id={document.id}
                        data-highlighted={
                          highlighted === document.id ? 'true' : undefined
                        }
                        className={cn(
                          highlighted === document.id && 'bg-muted ring-2 ring-ring',
                        )}
                      >
                        <TableCell className="font-medium">
                          <div className="flex min-w-0 items-center gap-2">
                            <FileTypeIcon fileType={document.file_type} />
                            <button
                              type="button"
                              className="block min-w-0 truncate rounded-sm text-left hover:underline focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                              title={document.title}
                              aria-label={`Open ${document.title}`}
                              onClick={() => setPreviewing(document)}
                            >
                              {document.title}
                            </button>
                          </div>
                          {document.parse_status === 'failed' &&
                            document.parse_error && (
                              <p className="mt-1 text-xs break-words text-destructive">
                                {document.parse_error}
                              </p>
                            )}
                          <p className="mt-1 text-xs break-words whitespace-normal text-muted-foreground md:hidden">
                            {facts.type} · {facts.size}
                          </p>
                          <p className="mt-0.5 text-xs break-words whitespace-normal text-muted-foreground md:hidden">
                            {facts.uploaded} · {facts.owner}
                          </p>
                        </TableCell>
                        <TableCell>
                          <Badge variant={STATUS[document.parse_status].variant}>
                            {STATUS[document.parse_status].label}
                          </Badge>
                        </TableCell>
                        <TableCell className="hidden md:table-cell">
                          {facts.type}
                        </TableCell>
                        <TableCell className="hidden md:table-cell">
                          {facts.size}
                        </TableCell>
                        <TableCell className="hidden md:table-cell">
                          {facts.uploaded}
                        </TableCell>
                        <TableCell className="hidden md:table-cell">
                          {facts.owner}
                        </TableCell>
                        <TableCell className="text-right">
                          {document.owned && (
                            <Button
                              variant="ghost"
                              size="icon-sm"
                              aria-label={`Delete ${document.title}`}
                              onClick={() => setDeleting(document)}
                            >
                              <Trash2 />
                            </Button>
                          )}
                        </TableCell>
                      </TableRow>
                    );
                  })}
                </TableBody>
              </Table>
            </>
          ) : null}

          {shownPage > 0 && (
            <DocumentsPager
              page={shownPage}
              total={total}
              pageSize={PAGE_SIZE}
              disabled={loading}
              onChange={onPageChange}
            />
          )}

          {error && (
            <p role="alert" className="py-2 text-sm text-destructive">
              {error}
            </p>
          )}
        </div>
      </div>

      {previewing && (
        <DocumentPreview
          key={previewing.id}
          apiKey={apiKey}
          document={previewing}
          onClose={() => setPreviewing(null)}
          onUnauthorized={onUnauthorized}
        />
      )}

      <UploadDialog
        apiKey={apiKey}
        principal={principal}
        open={uploadOpen}
        onOpenChange={setUploadOpen}
        onUnauthorized={onUnauthorized}
        onUploaded={handleUploaded}
        onDuplicate={revealDocument}
        eventsByDocument={eventsByDocument}
      />

      <AlertDialog
        open={deleting !== null}
        onOpenChange={(open) => {
          if (!open) setDeleting(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete {deleting?.title}?</AlertDialogTitle>
            <AlertDialogDescription>
              This removes it and everything derived from it.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              className="bg-destructive text-white hover:bg-destructive/90 dark:bg-destructive/60"
              onClick={() => {
                void confirmDelete();
              }}
            >
              Delete
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
