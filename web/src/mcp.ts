import type {
  MCPFailure,
  MCPFailureCause,
  MCPServerStatus,
} from './types';

/** McpBadgeVariant is the Badge style one MCP status uses. */
export type McpBadgeVariant = 'default' | 'secondary' | 'destructive' | 'outline';

/** McpStatusMeta is one MCP status's label, badge and Connect behaviour. */
export interface McpStatusMeta {
  label: string;
  variant: McpBadgeVariant;
  /** connect is the OAuth action the status offers; absent when none. */
  connect?: 'connect' | 'reconnect';
  /** settle is how a change to this status settles a waiting Connect. */
  settle: 'success' | 'failure';
}

/**
 * MCP_STATUS_META maps every status to its label, badge, OAuth action and how
 * a poll reads a change to it.
 */
export const MCP_STATUS_META: Record<MCPServerStatus, McpStatusMeta> = {
  connected: { label: 'Connected', variant: 'default', settle: 'success' },
  failed: { label: 'Failed', variant: 'destructive', connect: 'connect', settle: 'failure' },
  conflict: { label: 'Conflict', variant: 'destructive', settle: 'failure' },
  needs_reconnect: {
    label: 'Needs reconnecting',
    variant: 'destructive',
    connect: 'reconnect',
    settle: 'failure',
  },
  not_connected: {
    label: 'Not connected',
    variant: 'outline',
    connect: 'connect',
    settle: 'failure',
  },
};

const CAUSE_TEXT: Record<MCPFailureCause, string> = {
  timeout: 'The server did not answer before the timeout.',
  canceled: 'The connection was canceled.',
  server_error: 'The server answered with an error.',
  transport: 'The server could not be reached.',
  unauthorized: 'The server rejected the authentication.',
  not_connected: 'The server needs an OAuth connection.',
  needs_reconnect: 'The server needs reconnecting.',
  secret_key_missing:
    'A stored secret cannot be read because TRELIS_SECRET_KEY is not set.',
  secret_unreadable: 'A stored secret could not be read.',
  storage: 'The stored server state could not be read or written.',
};

/** mcpFailureText renders one classified failure as a readable phrase. */
export function mcpFailureText(failure: MCPFailure): string {
  const text = CAUSE_TEXT[failure.cause];
  if (failure.cause === 'server_error' && failure.code !== undefined) {
    return `${text} (code ${failure.code})`;
  }
  return text;
}

const MCP_NAME_PATTERN = /^[a-zA-Z0-9_-]+$/;

/**
 * isValidMcpName reports whether name is a server or tool name the API
 * accepts: letters, numbers, _ and -, with no "__".
 */
export function isValidMcpName(name: string): boolean {
  return MCP_NAME_PATTERN.test(name) && !name.includes('__');
}

const DURATION_PATTERN = /^(\d+(\.\d+)?(ns|us|µs|ms|s|m|h))+$/;
const DURATION_FACTORS: Record<string, number> = {
  ns: 1,
  us: 1e3,
  'µs': 1e3,
  ms: 1e6,
  s: 1e9,
  m: 6e10,
  h: 3.6e12,
};

/** isPositiveDuration reports whether value is a Go duration greater than 0. */
function isPositiveDuration(value: string): boolean {
  if (!DURATION_PATTERN.test(value)) return false;
  const total = value
    .match(/\d+(?:\.\d+)?(?:ns|us|µs|ms|s|m|h)/g)
    ?.reduce((sum, part) => {
      const [, amount, unit] =
        /^(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)$/.exec(part) ?? [];
      return sum + Number(amount) * DURATION_FACTORS[unit];
    }, 0);
  return (total ?? 0) > 0;
}

/**
 * mcpEndpointError returns the client-side message for a bad endpoint or
 * timeout, or the empty string. The server remains the authority.
 */
export function mcpEndpointError(url: string, timeout: string): string {
  if (!url.trim()) return 'Enter the server URL.';
  if (timeout.trim() && !isPositiveDuration(timeout.trim())) {
    return 'Timeout must be a Go duration such as 30s.';
  }
  return '';
}
