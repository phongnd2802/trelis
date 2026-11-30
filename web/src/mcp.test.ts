import { describe, expect, it } from 'vitest';

import {
  isValidMcpName,
  MCP_STATUS_META,
  mcpEndpointError,
  mcpFailureText,
} from './mcp';

describe('mcpFailureText', () => {
  it('renders a fixed cause and the code for a server error', () => {
    expect(mcpFailureText({ cause: 'server_error', code: -32000 })).toBe(
      'The server answered with an error. (code -32000)',
    );
    expect(mcpFailureText({ cause: 'timeout' })).toBe(
      'The server did not answer before the timeout.',
    );
  });
});

describe('MCP_STATUS_META', () => {
  it('offers Connect for a failed or not-connected OAuth server', () => {
    expect(MCP_STATUS_META.failed).toMatchObject({ label: 'Failed', connect: 'connect' });
    expect(MCP_STATUS_META.not_connected).toMatchObject({
      label: 'Not connected',
      connect: 'connect',
    });
  });

  it('offers Reconnect only for needs_reconnect', () => {
    expect(MCP_STATUS_META.needs_reconnect).toMatchObject({
      label: 'Needs reconnecting',
      connect: 'reconnect',
    });
    expect(MCP_STATUS_META.connected.connect).toBeUndefined();
    expect(MCP_STATUS_META.conflict.connect).toBeUndefined();
  });

  it('settles a change to connected as success and every other change as failure', () => {
    expect(MCP_STATUS_META.connected.settle).toBe('success');
    for (const status of ['failed', 'conflict', 'needs_reconnect', 'not_connected'] as const) {
      expect(MCP_STATUS_META[status].settle).toBe('failure');
    }
  });
});

describe('isValidMcpName', () => {
  it('accepts letters, numbers, _ and -', () => {
    expect(isValidMcpName('docs_2-read')).toBe(true);
  });

  it('rejects an empty name, a space and a double underscore', () => {
    expect(isValidMcpName('')).toBe(false);
    expect(isValidMcpName('bad name')).toBe(false);
    expect(isValidMcpName('bad__name')).toBe(false);
  });
});

describe('mcpEndpointError', () => {
  it('needs a URL', () => {
    expect(mcpEndpointError('  ', '')).toBe('Enter the server URL.');
  });

  it('accepts an empty or positive Go duration', () => {
    expect(mcpEndpointError('http://mcp/mcp', '')).toBe('');
    expect(mcpEndpointError('http://mcp/mcp', '1m30s')).toBe('');
  });

  it('rejects a bad or zero duration', () => {
    expect(mcpEndpointError('http://mcp/mcp', 'banana')).toBe(
      'Timeout must be a Go duration such as 30s.',
    );
    expect(mcpEndpointError('http://mcp/mcp', '0s')).toBe(
      'Timeout must be a Go duration such as 30s.',
    );
  });
});
