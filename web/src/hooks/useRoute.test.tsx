import { act, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { ASK_PATH, DOCUMENTS_PATH, MCP_SERVERS_PATH, useRoute } from './useRoute';

function RouteProbe() {
  const { path, navigate, replace } = useRoute();
  return (
    <div>
      <span data-testid="path">{path}</span>
      <button type="button" onClick={() => navigate(ASK_PATH)}>
        Ask
      </button>
      <button type="button" onClick={() => navigate(DOCUMENTS_PATH)}>
        Documents
      </button>
      <button type="button" onClick={() => navigate(MCP_SERVERS_PATH)}>
        MCP Servers
      </button>
      <button type="button" onClick={() => replace(ASK_PATH)}>
        Replace with Ask
      </button>
    </div>
  );
}

function path(): string {
  return screen.getByTestId('path').textContent ?? '';
}

describe('useRoute', () => {
  it('reads the path the app opened on', () => {
    window.history.replaceState(null, '', '/documents');

    render(<RouteProbe />);

    expect(path()).toBe('/documents');
  });

  it('pushes a navigation onto the history', async () => {
    const user = userEvent.setup();
    render(<RouteProbe />);

    await user.click(screen.getByRole('button', { name: 'Documents' }));

    expect(window.location.pathname).toBe(DOCUMENTS_PATH);
    expect(path()).toBe(DOCUMENTS_PATH);

    await act(async () => {
      window.history.back();
      // jsdom traverses its history on a timer, then fires popstate.
      await new Promise((resolve) => setTimeout(resolve, 0));
    });

    expect(window.location.pathname).toBe(ASK_PATH);
    expect(path()).toBe(ASK_PATH);
  });

  it('does not push the path that is already open', async () => {
    const push = vi.spyOn(window.history, 'pushState');
    const user = userEvent.setup();
    render(<RouteProbe />);

    await user.click(screen.getByRole('button', { name: 'Ask' }));

    expect(push).not.toHaveBeenCalled();
    expect(window.location.pathname).toBe(ASK_PATH);
  });

  it('follows the browser back and forward buttons', () => {
    render(<RouteProbe />);

    act(() => {
      window.history.pushState(null, '', '/documents');
      window.dispatchEvent(new PopStateEvent('popstate'));
    });
    expect(path()).toBe('/documents');

    act(() => {
      window.history.replaceState(null, '', '/');
      window.dispatchEvent(new PopStateEvent('popstate'));
    });
    expect(path()).toBe('/');
  });

  it('shows the Ask view and replaces an unknown path with /', () => {
    window.history.replaceState(null, '', '/unknown');

    render(<RouteProbe />);

    expect(path()).toBe('/');
    expect(window.location.pathname).toBe('/');
  });

  it('reads and navigates to the MCP Servers page', async () => {
    window.history.replaceState(null, '', '/mcp-servers');
    const user = userEvent.setup();
    render(<RouteProbe />);

    expect(path()).toBe(MCP_SERVERS_PATH);

    await user.click(screen.getByRole('button', { name: 'MCP Servers' }));

    expect(window.location.pathname).toBe(MCP_SERVERS_PATH);
    expect(path()).toBe(MCP_SERVERS_PATH);
  });

  it('replaces the address without pushing a history entry', async () => {
    window.history.replaceState(null, '', '/mcp-servers');
    const push = vi.spyOn(window.history, 'pushState');
    const replace = vi.spyOn(window.history, 'replaceState');
    const user = userEvent.setup();
    render(<RouteProbe />);

    await user.click(screen.getByRole('button', { name: 'Replace with Ask' }));

    expect(window.location.pathname).toBe(ASK_PATH);
    expect(path()).toBe(ASK_PATH);
    expect(push).not.toHaveBeenCalled();
    expect(replace).toHaveBeenCalledWith(null, '', ASK_PATH);
  });
});
