import { useEffect, useState, type FormEvent, type KeyboardEvent } from 'react';
import { X } from 'lucide-react';

import {
  createMcpServer,
  describeInlineError,
  isUnauthorized,
  testMcpServer,
  updateMcpServer,
} from '../api/client';
import { isValidMcpName, mcpEndpointError } from '../mcp';
import type {
  MCPAuthKind,
  MCPServer,
  MCPServerAuthInput,
  MCPServerCreate,
  MCPServerTestRequest,
  MCPServerUpdate,
  MCPToolInfo,
} from '../types';
import { SecretField } from './SecretField';
import { Button } from './ui/button';
import { Checkbox } from './ui/checkbox';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from './ui/dialog';
import { Input } from './ui/input';
import { Label } from './ui/label';
import { ToggleGroup, ToggleGroupItem } from './ui/toggle-group';

const AUTH_KINDS: ReadonlyArray<{ value: MCPAuthKind; label: string }> = [
  { value: 'none', label: 'None' },
  { value: 'header', label: 'Static header' },
  { value: 'oauth', label: 'OAuth' },
];

function isAuthKind(value: string): value is MCPAuthKind {
  return value === 'none' || value === 'header' || value === 'oauth';
}

function withTool(tools: string[], name: string, checked: boolean): string[] {
  if (checked) return tools.includes(name) ? tools : [...tools, name];
  return tools.filter((tool) => tool !== name);
}

interface McpServerDialogProps {
  apiKey: string;
  open: boolean;
  /** server is the stored server being edited; absent creates one. */
  server?: MCPServer;
  onOpenChange: (open: boolean) => void;
  onUnauthorized: () => void;
  onSaved: (server: MCPServer) => void;
}

/**
 * McpServerDialog creates or edits one stored HTTP MCP server: its endpoint,
 * timeout, allow-list and authentication. A connected server's offered tools
 * are the pickable list; otherwise a test connection lists them. A stored
 * secret is only ever shown as set.
 */
export function McpServerDialog({
  apiKey,
  open,
  server,
  onOpenChange,
  onUnauthorized,
  onSaved,
}: McpServerDialogProps) {
  const editing = server !== undefined;
  const [name, setName] = useState('');
  const [url, setUrl] = useState('');
  const [timeout, setTimeoutValue] = useState('');
  const [authKind, setAuthKind] = useState<MCPAuthKind>('none');
  const [headerName, setHeaderName] = useState('');
  const [headerSecret, setHeaderSecret] = useState('');
  const [clientId, setClientId] = useState('');
  const [clientSecret, setClientSecret] = useState('');
  const [tools, setTools] = useState<string[]>([]);
  const [toolDraft, setToolDraft] = useState('');
  const [tested, setTested] = useState<MCPToolInfo[] | null>(null);
  const [testing, setTesting] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [toolError, setToolError] = useState('');

  useEffect(() => {
    if (!open) {
      setHeaderSecret('');
      setClientSecret('');
      return;
    }
    setName(server?.name ?? '');
    setUrl(server?.url ?? '');
    setTimeoutValue(server?.timeout ?? '');
    setAuthKind(server?.auth.kind ?? 'none');
    setHeaderName(server?.auth.header_name ?? '');
    setClientId(server?.auth.client_id ?? '');
    setHeaderSecret('');
    setClientSecret('');
    setTools(server?.tools ?? []);
    setToolDraft('');
    setTested(server?.status === 'connected' ? server.offered_tools : null);
    setTesting(false);
    setSaving(false);
    setError('');
    setToolError('');
  }, [open, server]);

  const storedHeaderSecret =
    editing && server.auth.kind === 'header' && server.auth.header_value_set;
  const storedClientSecret =
    editing && server.auth.kind === 'oauth' && server.auth.client_secret_set;
  const urlChanged = editing && url.trim() !== (server.url ?? '');
  const headerNeedsSecret =
    authKind === 'header' && (!storedHeaderSecret || urlChanged);
  const clientSecretNeedsReentry =
    authKind === 'oauth' && urlChanged && storedClientSecret;

  const offered = new Set((tested ?? []).map((tool) => tool.name));
  const missing =
    tested === null ? [] : tools.filter((name) => !offered.has(name));

  function reportFailure(err: unknown) {
    if (isUnauthorized(err)) {
      onUnauthorized();
      return;
    }
    setError(describeInlineError(err));
  }

  function addTool(raw: string) {
    const next = raw.trim();
    if (!next) return;
    if (!isValidMcpName(next)) {
      setToolError(
        'Tool names use letters, numbers, _ and - and must not contain __.',
      );
      return;
    }
    setTools((current) => (current.includes(next) ? current : [...current, next]));
    setToolDraft('');
    setToolError('');
  }

  function handleToolKeyDown(event: KeyboardEvent<HTMLInputElement>) {
    if (event.key !== 'Enter' && event.key !== ',') return;
    event.preventDefault();
    addTool(event.currentTarget.value);
  }

  function authBody(): MCPServerAuthInput {
    if (authKind === 'header') {
      const input: MCPServerAuthInput = {
        kind: 'header',
        header_name: headerName.trim(),
      };
      if (headerSecret !== '') input.header_value = headerSecret;
      return input;
    }
    if (authKind === 'oauth') {
      const input: MCPServerAuthInput = { kind: 'oauth' };
      if (clientId.trim() !== '') input.client_id = clientId.trim();
      if (clientSecret !== '') input.client_secret = clientSecret;
      return input;
    }
    return { kind: 'none' };
  }

  function validationMessage(sentTools: string[]): string {
    if (!editing) {
      const next = name.trim();
      if (!next) return 'Enter a server name.';
      if (!isValidMcpName(next)) {
        return 'A server name uses letters, numbers, _ or -, with no __.';
      }
    }
    const endpoint = mcpEndpointError(url, timeout);
    if (endpoint) return endpoint;
    if (authKind === 'header') {
      if (!headerName.trim()) return 'Enter the header name.';
      if (headerNeedsSecret && headerSecret === '') {
        return urlChanged && storedHeaderSecret
          ? 'The URL changed. Enter the header secret again.'
          : 'Enter the header secret.';
      }
    }
    if (authKind === 'oauth' && clientSecretNeedsReentry && clientSecret === '') {
      return 'The URL changed. Enter the client secret again.';
    }
    if (sentTools.length === 0) return 'Choose at least one tool.';
    return '';
  }

  async function testConnection() {
    if (testing) return;
    const endpoint = mcpEndpointError(url, timeout);
    if (endpoint) {
      setError(endpoint);
      return;
    }

    const request: MCPServerTestRequest = { url: url.trim() };
    if (timeout.trim()) request.timeout = timeout.trim();
    if (authKind === 'header' && headerName.trim() !== '' && headerSecret !== '') {
      request.auth = {
        kind: 'header',
        header_name: headerName.trim(),
        header_value: headerSecret,
      };
    }

    setTesting(true);
    setError('');
    try {
      const result = await testMcpServer(apiKey, request);
      setTested(result.tools);
    } catch (err) {
      reportFailure(err);
    } finally {
      setTesting(false);
    }
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (saving) return;

    const draft = toolDraft.trim();
    let sentTools = tools;
    if (draft) {
      if (!isValidMcpName(draft)) {
        setToolError(
          'Tool names use letters, numbers, _ and - and must not contain __.',
        );
        return;
      }
      sentTools = tools.includes(draft) ? tools : [...tools, draft];
      setTools(sentTools);
      setToolDraft('');
    }

    const message = validationMessage(sentTools);
    if (message) {
      setError(message);
      return;
    }

    setSaving(true);
    setError('');
    setToolError('');
    const body: MCPServerCreate | MCPServerUpdate = {
      url: url.trim(),
      tools: sentTools,
      auth: authBody(),
    };
    if (timeout.trim()) body.timeout = timeout.trim();

    try {
      const saved = editing
        ? await updateMcpServer(apiKey, server.name, body)
        : await createMcpServer(apiKey, { ...body, name: name.trim() });
      onSaved(saved);
    } catch (err) {
      reportFailure(err);
    } finally {
      setSaving(false);
    }
  }

  const toolsHint =
    authKind === 'oauth'
      ? 'Connect first to list the tools.'
      : 'Test the connection to list the tools this server offers.';

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {editing ? 'Edit MCP server' : 'Add MCP server'}
          </DialogTitle>
          <DialogDescription>
            {editing
              ? 'Change the endpoint, timeout, tools or authentication. The name cannot change.'
              : 'Connect one HTTP MCP server and pick the tools it may offer.'}
          </DialogDescription>
        </DialogHeader>

        <form className="space-y-4" onSubmit={submit}>
          <div className="space-y-2">
            <Label htmlFor="mcp-name">Name</Label>
            <Input
              id="mcp-name"
              value={name}
              disabled={editing}
              placeholder="docs"
              onChange={(event) => setName(event.target.value)}
            />
            {editing && (
              <p className="text-xs text-muted-foreground">
                A server's name cannot change.
              </p>
            )}
          </div>

          <div className="space-y-2">
            <Label htmlFor="mcp-url">URL</Label>
            <Input
              id="mcp-url"
              value={url}
              placeholder="https://mcp.example.com/mcp"
              onChange={(event) => setUrl(event.target.value)}
            />
          </div>

          <div className="space-y-2">
            <Label htmlFor="mcp-timeout">Timeout</Label>
            <Input
              id="mcp-timeout"
              value={timeout}
              placeholder="30s"
              onChange={(event) => setTimeoutValue(event.target.value)}
            />
            <p className="text-xs text-muted-foreground">
              A Go duration such as 30s or 1m. Leave empty for the 30s default.
            </p>
          </div>

          <div className="space-y-2">
            <Label id="mcp-auth-label">Authentication</Label>
            <ToggleGroup
              type="single"
              value={authKind}
              onValueChange={(value) => {
                if (isAuthKind(value)) setAuthKind(value);
              }}
              aria-labelledby="mcp-auth-label"
              variant="outline"
              size="sm"
              className="w-full"
            >
              {AUTH_KINDS.map((option) => (
                <ToggleGroupItem key={option.value} value={option.value}>
                  {option.label}
                </ToggleGroupItem>
              ))}
            </ToggleGroup>
          </div>

          {authKind === 'header' && (
            <div className="space-y-4 rounded-md border p-3">
              <div className="space-y-2">
                <Label htmlFor="mcp-header-name">Header name</Label>
                <Input
                  id="mcp-header-name"
                  value={headerName}
                  placeholder="X-API-Key"
                  onChange={(event) => setHeaderName(event.target.value)}
                />
              </div>

              <SecretField
                id="mcp-header-secret"
                label="Header secret"
                setText="Secret set"
                value={headerSecret}
                onChange={setHeaderSecret}
                stored={storedHeaderSecret}
                needsReentry={storedHeaderSecret && urlChanged}
                reentryNote="The URL changed. Enter the header secret again."
                testHint="Testing needs the secret entered again."
              />
            </div>
          )}

          {authKind === 'oauth' && (
            <div className="space-y-4 rounded-md border p-3">
              <div className="space-y-2">
                <Label htmlFor="mcp-client-id">Client ID</Label>
                <Input
                  id="mcp-client-id"
                  value={clientId}
                  placeholder="Optional"
                  onChange={(event) => setClientId(event.target.value)}
                />
              </div>

              <SecretField
                id="mcp-client-secret"
                label="Client secret"
                setText="Client secret set"
                value={clientSecret}
                onChange={setClientSecret}
                stored={storedClientSecret}
                needsReentry={storedClientSecret && urlChanged}
                reentryNote="The URL changed. Enter the client secret again."
              />

              <p className="text-xs text-muted-foreground">
                Save the server, then Connect to open its consent page. Connect
                tests an OAuth server.
              </p>
            </div>
          )}

          <div className="space-y-3 rounded-md border p-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <p className="text-sm font-medium">Tools</p>
              {authKind !== 'oauth' && (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={testing}
                  onClick={() => {
                    void testConnection();
                  }}
                >
                  {testing ? 'Testing…' : 'Test connection'}
                </Button>
              )}
            </div>

            {tested === null ? (
              <p className="text-xs text-muted-foreground">{toolsHint}</p>
            ) : tested.length === 0 ? (
              <p className="text-sm text-muted-foreground">
                This server offers no tools.
              </p>
            ) : (
              <ul
                aria-label="Tools offered"
                className="max-h-56 space-y-2 overflow-y-auto"
              >
                {tested.map((tool) => (
                  <li key={tool.name} className="flex items-start gap-2">
                    <Checkbox
                      id={`mcp-tool-${tool.name}`}
                      checked={tools.includes(tool.name)}
                      onCheckedChange={(checked) =>
                        setTools((current) =>
                          withTool(current, tool.name, checked === true),
                        )
                      }
                    />
                    <div className="min-w-0 space-y-0.5">
                      <Label htmlFor={`mcp-tool-${tool.name}`}>
                        {tool.name}
                      </Label>
                      {tool.description && (
                        <p className="text-xs break-words text-muted-foreground">
                          {tool.description}
                        </p>
                      )}
                    </div>
                  </li>
                ))}
              </ul>
            )}

            {tested !== null && missing.length > 0 && (
              <div className="space-y-1">
                <p className="text-sm font-medium">Selected but not offered</p>
                <ul className="space-y-1">
                  {missing.map((name) => (
                    <li
                      key={name}
                      className="flex items-center justify-between gap-2"
                    >
                      <span className="flex items-center gap-2 text-sm">
                        <Checkbox
                          checked={false}
                          disabled
                          aria-label={`${name} not offered`}
                        />
                        <span>
                          {name}{' '}
                          <span className="text-muted-foreground">
                            (not offered)
                          </span>
                        </span>
                      </span>
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        onClick={() =>
                          setTools((current) =>
                            current.filter((tool) => tool !== name),
                          )
                        }
                      >
                        Remove
                      </Button>
                    </li>
                  ))}
                </ul>
              </div>
            )}

            {tested === null && tools.length > 0 && (
              <div className="flex flex-wrap gap-1">
                {tools.map((name) => (
                  <span
                    key={name}
                    className="inline-flex items-center gap-1 rounded-md border bg-muted px-2 py-0.5 text-xs"
                  >
                    {name}
                    <button
                      type="button"
                      aria-label={`Remove ${name}`}
                      className="rounded-xs text-muted-foreground hover:text-foreground"
                      onClick={() =>
                        setTools((current) =>
                          current.filter((tool) => tool !== name),
                        )
                      }
                    >
                      <X className="size-3" />
                    </button>
                  </span>
                ))}
              </div>
            )}

            <div className="flex gap-2">
              <Input
                id="mcp-tool-draft"
                value={toolDraft}
                placeholder="Add tool by name"
                aria-label="Add tool by name"
                onChange={(event) => {
                  setToolDraft(event.target.value);
                  setToolError('');
                }}
                onKeyDown={handleToolKeyDown}
              />
              <Button
                type="button"
                variant="outline"
                onClick={() => addTool(toolDraft)}
              >
                Add
              </Button>
            </div>
            {toolError && (
              <p className="text-xs text-destructive">{toolError}</p>
            )}
          </div>

          {error && (
            <p role="alert" className="text-sm text-destructive">
              {error}
            </p>
          )}

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => onOpenChange(false)}
            >
              Cancel
            </Button>
            <Button type="submit" disabled={saving}>
              {saving ? 'Saving…' : 'Save'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
