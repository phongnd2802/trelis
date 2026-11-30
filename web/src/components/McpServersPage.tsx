import { useCallback, useEffect, useRef, useState } from 'react';
import { Pencil, Plug, Plus, Trash2 } from 'lucide-react';

import {
  deleteMcpServer,
  describeError,
  describeInlineError,
  isUnauthorized,
  listMcpServers,
} from '../api/client';
import { useIsMobile } from '../hooks/use-mobile';
import { useMcpConnect, type McpConnectNotice } from '../hooks/useMcpConnect';
import { cn } from '../lib/utils';
import { MCP_STATUS_META, mcpFailureText } from '../mcp';
import type { MCPServer, MCPServerAuth, MCPServerStatus } from '../types';
import { McpServerDialog } from './McpServerDialog';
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

function endpointText(server: MCPServer): string {
  return server.transport === 'http' ? (server.url ?? '') : server.transport;
}

function authText(auth: MCPServerAuth): string {
  if (auth.kind === 'header') {
    return auth.header_name ? `Header ${auth.header_name}` : 'Static header';
  }
  if (auth.kind === 'oauth') return 'OAuth';
  return 'No auth';
}

function StatusBadge({ status }: { status: MCPServerStatus }) {
  const meta = MCP_STATUS_META[status];
  return <Badge variant={meta.variant}>{meta.label}</Badge>;
}

function SourceBadge({ server }: { server: MCPServer }) {
  return (
    <Badge variant="outline">
      {server.source === 'api' ? 'UI' : 'Config'}
    </Badge>
  );
}

function ToolList({ server }: { server: MCPServer }) {
  if (server.tools.length === 0) {
    return <span className="text-xs text-muted-foreground">None</span>;
  }
  return (
    <div className="flex flex-wrap gap-1 whitespace-normal">
      {server.tools.map((tool) => {
        const missing = server.missing_tools.includes(tool);
        return (
          <span
            key={tool}
            className={cn(
              'inline-flex flex-wrap items-center gap-1 rounded-md border bg-muted px-1.5 py-0.5 text-xs',
              missing && 'border-destructive/40 text-destructive',
            )}
          >
            {tool}
            {missing && <span>(not offered)</span>}
          </span>
        );
      })}
    </div>
  );
}

function ConnectNoticeLine({
  name,
  notice,
}: {
  name: string;
  notice?: McpConnectNotice;
}) {
  return (
    <>
      {notice?.kind === 'waiting' && (
        <p role="status" className="text-xs text-muted-foreground">
          Waiting for consent…
        </p>
      )}
      {notice?.kind === 'timed-out' && (
        <p role="status" className="text-xs text-destructive">
          Consent not completed
        </p>
      )}
      {notice?.kind === 'failed' && (
        <p role="alert" className="text-xs text-destructive">
          {notice.message}
        </p>
      )}
      {notice?.kind === 'waiting' && notice.link && (
        <a
          href={notice.link}
          target="_blank"
          rel="noopener noreferrer"
          aria-label={`Open consent page for ${name}`}
          className="text-xs font-medium underline underline-offset-4"
        >
          Open consent page
        </a>
      )}
    </>
  );
}

function ServerActions({
  server,
  notice,
  onConnect,
  onEdit,
  onDelete,
}: {
  server: MCPServer;
  notice?: McpConnectNotice;
  onConnect: (server: MCPServer) => void;
  onEdit: (server: MCPServer) => void;
  onDelete: (server: MCPServer) => void;
}) {
  if (server.source === 'config') {
    return (
      <p className="text-xs break-words whitespace-normal text-muted-foreground">
        Edited in config/trelis.yaml
      </p>
    );
  }

  const meta = MCP_STATUS_META[server.status];
  const connectable = server.auth.kind === 'oauth' && meta.connect !== undefined;
  const label = meta.connect === 'reconnect' ? 'Reconnect' : 'Connect';

  return (
    <div className="flex flex-wrap items-center gap-1 whitespace-normal">
      {connectable && (
        <Button
          variant="outline"
          size="sm"
          aria-label={`${label} ${server.name}`}
          disabled={notice?.kind === 'waiting'}
          onClick={() => onConnect(server)}
        >
          <Plug />
          {label}
        </Button>
      )}
      <Button
        variant="ghost"
        size="icon-sm"
        aria-label={`Edit ${server.name}`}
        onClick={() => onEdit(server)}
      >
        <Pencil />
      </Button>
      <Button
        variant="ghost"
        size="icon-sm"
        aria-label={`Delete ${server.name}`}
        onClick={() => onDelete(server)}
      >
        <Trash2 />
      </Button>
    </div>
  );
}

function ServerIdentity({ server }: { server: MCPServer }) {
  return (
    <div className="min-w-0 space-y-1 whitespace-normal">
      <p className="font-medium break-all">{server.name}</p>
      <p className="text-xs break-all text-muted-foreground">
        {endpointText(server)} · {server.timeout} · {authText(server.auth)}
      </p>
      {server.last_error && (
        <p className="text-xs break-words text-destructive">
          {mcpFailureText(server.last_error)}
        </p>
      )}
    </div>
  );
}

interface McpServersPageProps {
  apiKey: string;
  onUnauthorized: () => void;
}

/**
 * McpServersPage lists every MCP server, tests and stores HTTP servers through
 * a dialog, deletes stored ones after confirming, and follows an OAuth Connect
 * until the server reports connected.
 */
export function McpServersPage({ apiKey, onUnauthorized }: McpServersPageProps) {
  const isMobile = useIsMobile();
  const [servers, setServers] = useState<MCPServer[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<MCPServer | null>(null);
  const [deleting, setDeleting] = useState<MCPServer | null>(null);
  const [highlighted, setHighlighted] = useState<string | null>(null);
  const live = useRef(true);

  const reportFailure = useCallback(
    (err: unknown, inline = false) => {
      if (isUnauthorized(err)) {
        onUnauthorized();
        return true;
      }
      // A list load follows Documents and shows the API's message; a user
      // action uses the inline describer so a 500 never leaks its internal
      // text next to the control.
      setError(inline ? describeInlineError(err) : describeError(err));
      return false;
    },
    [onUnauthorized],
  );

  const load = useCallback(
    async (initial: boolean) => {
      if (initial) setLoading(true);
      try {
        const list = await listMcpServers(apiKey);
        if (!live.current) return;
        setServers(list);
        setError('');
      } catch (err) {
        if (!live.current) return;
        reportFailure(err);
      } finally {
        if (initial && live.current) setLoading(false);
      }
    },
    [apiKey, reportFailure],
  );

  useEffect(() => {
    live.current = true;
    void load(true);
    return () => {
      live.current = false;
    };
  }, [load]);

  const refresh = useCallback(() => load(false), [load]);

  const handleConnected = useCallback(() => {
    void refresh();
  }, [refresh]);

  const { notices, startConnect } = useMcpConnect({
    apiKey,
    onUnauthorized,
    onServers: setServers,
    onConnected: handleConnected,
  });

  useEffect(() => {
    if (!highlighted) return;
    const timer = setTimeout(() => setHighlighted(null), 5000);
    return () => clearTimeout(timer);
  }, [highlighted]);

  const openCreate = useCallback(() => {
    setEditing(null);
    setDialogOpen(true);
  }, []);

  const openEdit = useCallback((server: MCPServer) => {
    setEditing(server);
    setDialogOpen(true);
  }, []);

  const handleSaved = useCallback(
    (saved: MCPServer) => {
      setDialogOpen(false);
      setEditing(null);
      if (saved.auth.kind === 'oauth' && saved.status !== 'connected') {
        setHighlighted(saved.name);
      }
      void refresh();
    },
    [refresh],
  );

  async function confirmDelete() {
    if (!deleting) return;
    const target = deleting;
    setError('');
    try {
      await deleteMcpServer(apiKey, target.name);
    } catch (err) {
      reportFailure(err, true);
      return;
    }

    setDeleting(null);
    await refresh();
  }

  return (
    <>
      <div className="flex min-h-0 flex-1 flex-col">
        <header className="flex flex-wrap items-center justify-between gap-3 border-b px-4 py-4 md:px-6">
          <div className="min-w-0 space-y-0.5">
            <h2 className="text-xl font-semibold">MCP Servers</h2>
            <p className="text-sm text-muted-foreground">
              {servers.length} {servers.length === 1 ? 'server' : 'servers'}
            </p>
          </div>
          <Button onClick={openCreate}>
            <Plus />
            Add server
          </Button>
        </header>

        <div className="min-h-0 flex-1 overflow-y-auto px-4 py-4 md:px-6">
          {loading && servers.length === 0 ? (
            <p className="text-sm text-muted-foreground">
              Loading MCP servers…
            </p>
          ) : servers.length === 0 && !error ? (
            <p className="text-sm text-muted-foreground">
              No MCP servers yet. Add one to offer its tools.
            </p>
          ) : servers.length === 0 ? null : isMobile ? (
            <ul className="space-y-3">
              {servers.map((server) => (
                <li
                  key={server.name}
                  data-mcp-server={server.name}
                  data-highlighted={
                    highlighted === server.name ? 'true' : undefined
                  }
                  className={cn(
                    'space-y-2 rounded-lg border p-3',
                    highlighted === server.name && 'bg-muted ring-2 ring-ring',
                  )}
                >
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <ServerIdentity server={server} />
                    <div className="flex flex-wrap items-center gap-1">
                      <SourceBadge server={server} />
                      <StatusBadge status={server.status} />
                    </div>
                  </div>
                  <ConnectNoticeLine
                    name={server.name}
                    notice={notices[server.name]}
                  />
                  <ToolList server={server} />
                  <ServerActions
                    server={server}
                    notice={notices[server.name]}
                    onConnect={startConnect}
                    onEdit={openEdit}
                    onDelete={setDeleting}
                  />
                </li>
              ))}
            </ul>
          ) : (
            <Table className="table-fixed">
              <TableHeader>
                <TableRow>
                  <TableHead>Server</TableHead>
                  <TableHead className="w-16">Source</TableHead>
                  <TableHead className="w-36">Status</TableHead>
                  <TableHead className="w-36">Tools</TableHead>
                  <TableHead className="w-52">
                    <span className="sr-only">Actions</span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {servers.map((server) => (
                  <TableRow
                    key={server.name}
                    data-mcp-server={server.name}
                    data-highlighted={
                      highlighted === server.name ? 'true' : undefined
                    }
                    className={cn(
                      highlighted === server.name && 'bg-muted ring-2 ring-ring',
                    )}
                  >
                    <TableCell className="align-top">
                      <ServerIdentity server={server} />
                    </TableCell>
                    <TableCell className="align-top">
                      <SourceBadge server={server} />
                    </TableCell>
                    <TableCell className="align-top whitespace-normal">
                      <div className="space-y-1">
                        <StatusBadge status={server.status} />
                        <ConnectNoticeLine
                          name={server.name}
                          notice={notices[server.name]}
                        />
                      </div>
                    </TableCell>
                    <TableCell className="align-top">
                      <ToolList server={server} />
                    </TableCell>
                    <TableCell className="text-right align-top">
                      <ServerActions
                        server={server}
                        notice={notices[server.name]}
                        onConnect={startConnect}
                        onEdit={openEdit}
                        onDelete={setDeleting}
                      />
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}

          {error && (
            <p role="alert" className="py-2 text-sm text-destructive">
              {error}
            </p>
          )}
        </div>
      </div>

      <McpServerDialog
        apiKey={apiKey}
        open={dialogOpen}
        server={editing ?? undefined}
        onOpenChange={(open) => {
          setDialogOpen(open);
          if (!open) setEditing(null);
        }}
        onUnauthorized={onUnauthorized}
        onSaved={handleSaved}
      />

      <AlertDialog
        open={deleting !== null}
        onOpenChange={(open) => {
          if (!open) setDeleting(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete {deleting?.name}?</AlertDialogTitle>
            <AlertDialogDescription>
              The server is removed and its tools are no longer offered.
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
