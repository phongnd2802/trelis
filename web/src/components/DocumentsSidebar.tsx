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
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuItem,
} from './ui/sidebar';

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

interface DocumentsSidebarProps {
  apiKey: string;
  principal: Principal;
  onUnauthorized: () => void;
}

/**
 * DocumentsSidebar lists the Documents the caller can read, uploads a Source
 * File with an Access List, follows its ingest, and deletes owned Documents
 * after confirming.
 */
export function DocumentsSidebar({
  apiKey,
  principal,
  onUnauthorized,
}: DocumentsSidebarProps) {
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
  const rowRefs = useRef(new Map<string, HTMLElement>());

  const reportFailure = useCallback(
    (err: unknown) => {
      if (isUnauthorized(err)) {
        onUnauthorized();
        return;
      }
      setError(describeError(err));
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
      if (isUnauthorized(err)) {
        onUnauthorized();
        return;
      }
      setError('Could not refresh the list.');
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
      <SidebarGroup className="min-h-0">
        <div className="flex items-center justify-between gap-2 px-2">
          <SidebarGroupLabel className="h-auto px-0">Documents</SidebarGroupLabel>
          <Button variant="outline" size="xs" onClick={() => setUploadOpen(true)}>
            <Upload />
            Upload
          </Button>
        </div>
        <SidebarGroupContent>
          {loading && documents.length === 0 ? (
            <p className="px-2 py-1 text-sm text-muted-foreground">
              Loading Documents…
            </p>
          ) : documents.length === 0 && !error ? (
            <p className="px-2 py-1 text-sm text-muted-foreground">
              No Documents yet
            </p>
          ) : documents.length === 0 ? null : (
            <SidebarMenu>
              {documents.map((document) => (
                <SidebarMenuItem
                  key={document.id}
                  ref={(node) => {
                    if (node) rowRefs.current.set(document.id, node);
                    else rowRefs.current.delete(document.id);
                  }}
                  data-document-id={document.id}
                  data-highlighted={highlighted === document.id ? 'true' : undefined}
                  className={cn(
                    'rounded-md',
                    highlighted === document.id && 'bg-sidebar-accent ring-2 ring-ring',
                  )}
                >
                  <div className="flex items-start gap-1 rounded-md p-2 hover:bg-sidebar-accent">
                    <div className="min-w-0 flex-1 space-y-1">
                      <p className="truncate text-sm font-medium" title={document.title}>
                        {document.title}
                      </p>
                      <Badge variant={STATUS[document.parse_status].variant}>
                        {STATUS[document.parse_status].label}
                      </Badge>
                      {document.parse_status === 'failed' && document.parse_error && (
                        <p className="text-xs break-words text-destructive">
                          {document.parse_error}
                        </p>
                      )}
                    </div>
                    {document.owned && (
                      <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label={`Delete ${document.title}`}
                        onClick={() => setDeleting(document)}
                      >
                        <Trash2 />
                      </Button>
                    )}
                  </div>
                </SidebarMenuItem>
              ))}
            </SidebarMenu>
          )}

          {!loading && documents.length < total && (
            <Button
              variant="ghost"
              size="sm"
              className="w-full"
              disabled={loadingMore}
              onClick={loadMore}
            >
              {loadingMore ? 'Loading…' : 'Load more'}
            </Button>
          )}

          {error && (
            <p role="alert" className="px-2 py-1 text-sm text-destructive">
              {error}
            </p>
          )}
        </SidebarGroupContent>
      </SidebarGroup>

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
