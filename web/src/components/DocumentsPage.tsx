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
import { cn } from '../lib/utils';
import type {
  DocumentRow,
  IngestEvent,
  ParseStatus,
  Principal,
} from '../types';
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

/** formatFileSize renders a Source File's size in bytes, KB, MB or GB. */
function formatFileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  const units = ['KB', 'MB', 'GB', 'TB'];
  let value = bytes / 1024;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  return `${value >= 10 ? value.toFixed(0) : value.toFixed(1)} ${units[unit]}`;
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
  onUnauthorized: () => void;
}

/**
 * DocumentsPage lists the Documents the caller can read, uploads a Source File
 * with an Access List, follows its ingest, and deletes owned Documents after
 * confirming.
 */
export function DocumentsPage({
  apiKey,
  principal,
  active,
  onUnauthorized,
}: DocumentsPageProps) {
  const [documents, setDocuments] = useState<DocumentRow[]>([]);
  const [total, setTotal] = useState(0);
  const [pagesLoaded, setPagesLoaded] = useState(0);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState('');
  const [uploadOpen, setUploadOpen] = useState(false);
  const [deleting, setDeleting] = useState<DocumentRow | null>(null);
  const [highlighted, setHighlighted] = useState<string | null>(null);
  const [eventsByDocument, setEventsByDocument] = useState<
    Record<string, IngestEvent[]>
  >({});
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

  useEffect(() => {
    if (active) return;
    setUploadOpen(false);
    setDeleting(null);
  }, [active]);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError('');

    listDocuments(apiKey, 1, PAGE_SIZE).then(
      (page) => {
        if (cancelled) return;
        setDocuments(page.documents);
        setTotal(page.total);
        setPagesLoaded(1);
      },
      (err: unknown) => {
        if (cancelled) return;
        reportFailure(err);
      },
    ).finally(() => {
      if (!cancelled) setLoading(false);
    });

    return () => {
      cancelled = true;
    };
  }, [apiKey, reportFailure]);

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

  async function loadMore() {
    setLoadingMore(true);
    setError('');
    try {
      const page = await listDocuments(apiKey, pagesLoaded + 1, PAGE_SIZE);
      setDocuments((current) => {
        const known = new Set(current.map((document) => document.id));
        return [
          ...current,
          ...page.documents.filter((document) => !known.has(document.id)),
        ];
      });
      setTotal(page.total);
      setPagesLoaded((current) => current + 1);
    } catch (err) {
      reportFailure(err);
    } finally {
      setLoadingMore(false);
    }
  }

  async function refreshLoadedPages() {
    const rows: DocumentRow[] = [];
    let latestTotal = 0;
    for (let page = 1; page <= Math.max(1, pagesLoaded); page += 1) {
      const result = await listDocuments(apiKey, page, PAGE_SIZE);
      if (page === 1) latestTotal = result.total;
      rows.push(...result.documents);
    }

    const known = new Set<string>();
    setDocuments(
      rows.filter((document) => {
        if (known.has(document.id)) return false;
        known.add(document.id);
        return true;
      }),
    );
    setTotal(latestTotal);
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
      await refreshLoadedPages();
    } catch (err) {
      reportFailure(err, 'Could not refresh the list.');
    }
  }

  function handleUploaded(document: DocumentRow) {
    insertDocument(document);
    setTotal((current) => current + 1);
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

        <div className="min-h-0 flex-1 overflow-y-auto px-4 py-4 md:px-6">
          {loading && documents.length === 0 ? (
            <p className="text-sm text-muted-foreground">Loading Documents…</p>
          ) : documents.length === 0 && !error ? (
            <p className="text-sm text-muted-foreground">
              No Documents yet. Upload one to start.
            </p>
          ) : documents.length === 0 ? null : (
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
                          <p className="truncate" title={document.title}>
                            {document.title}
                          </p>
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

              {documents.length < total && (
                <Button
                  variant="ghost"
                  size="sm"
                  className="mt-4 w-full"
                  disabled={loadingMore}
                  onClick={loadMore}
                >
                  {loadingMore ? 'Loading…' : 'Load more'}
                </Button>
              )}
            </>
          )}

          {error && (
            <p role="alert" className="py-2 text-sm text-destructive">
              {error}
            </p>
          )}
        </div>
      </div>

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
