import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { ASK_PATH, DOCUMENTS_PATH, MCP_SERVERS_PATH, useRoute } from './useRoute';

function RouteProbe() {
  const { path, page, navigate, replace, setPage } = useRoute();
  return (
    <div>
      <span data-testid="path">{path}</span>
      <span data-testid="page">{page}</span>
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
      <button type="button" onClick={() => setPage(1)}>
        Page 1
      </button>
      <button type="button" onClick={() => setPage(2)}>
        Page 2
      </button>
      <button type="button" onClick={() => setPage(3)}>
        Page 3
      </button>
      <button type="button" onClick={() => setPage(3, { replace: true })}>
        Replace with page 3
      </button>
    </div>
  );
}

function path(): string {
  return screen.getByTestId('path').textContent ?? '';
}

function page(): string {
  return screen.getByTestId('page').textContent ?? '';
}

async function goBack() {
  await act(async () => {
    window.history.back();
    // jsdom traverses its history on a timer, then fires popstate.
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
}

async function goForward() {
  await act(async () => {
    window.history.forward();
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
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

  it('reads the page out of a Documents link', () => {
    window.history.replaceState(null, '', '/documents?page=3');

    render(<RouteProbe />);

    expect(path()).toBe(DOCUMENTS_PATH);
    expect(page()).toBe('3');
  });

  it('shows page 1 off the Documents page', () => {
    window.history.replaceState(null, '', '/mcp-servers?page=3');

    render(<RouteProbe />);

    expect(page()).toBe('1');
  });

  it('shows page 1 for a missing or invalid page', () => {
    window.history.replaceState(null, '', '/documents?page=0');

    render(<RouteProbe />);

    expect(path()).toBe(DOCUMENTS_PATH);
    expect(page()).toBe('1');
  });

  it('pushes a page change and restores it with back and forward', async () => {
    window.history.replaceState(null, '', '/documents');
    const user = userEvent.setup();
    render(<RouteProbe />);

    expect(page()).toBe('1');

    await user.click(screen.getByRole('button', { name: 'Page 2' }));
    expect(window.location.pathname).toBe('/documents');
    expect(window.location.search).toBe('?page=2');
    expect(page()).toBe('2');

    await user.click(screen.getByRole('button', { name: 'Page 3' }));
    expect(window.location.search).toBe('?page=3');
    expect(page()).toBe('3');

    await goBack();
    await waitFor(() => expect(window.location.search).toBe('?page=2'));
    expect(page()).toBe('2');

    await goForward();
    await waitFor(() => expect(window.location.search).toBe('?page=3'));
    expect(page()).toBe('3');
  });

  it('writes page 1 without a page query', async () => {
    window.history.replaceState(null, '', '/documents?page=4');
    const user = userEvent.setup();
    render(<RouteProbe />);

    await user.click(screen.getByRole('button', { name: 'Page 1' }));

    expect(window.location.pathname).toBe('/documents');
    expect(window.location.search).toBe('');
    expect(page()).toBe('1');
  });

  it('replaces the address for a page change when asked', async () => {
    window.history.replaceState(null, '', '/documents');
    const push = vi.spyOn(window.history, 'pushState');
    const replace = vi.spyOn(window.history, 'replaceState');
    const user = userEvent.setup();
    render(<RouteProbe />);

    await user.click(screen.getByRole('button', { name: 'Replace with page 3' }));

    expect(window.location.search).toBe('?page=3');
    expect(page()).toBe('3');
    expect(push).not.toHaveBeenCalled();
    expect(replace).toHaveBeenCalledWith(null, '', '/documents?page=3');
  });

  it('drops the page query when Documents is opened from the sidebar', async () => {
    window.history.replaceState(null, '', '/documents?page=3');
    const user = userEvent.setup();
    render(<RouteProbe />);

    await user.click(screen.getByRole('button', { name: 'Documents' }));

    expect(window.location.pathname).toBe('/documents');
    expect(window.location.search).toBe('');
    expect(page()).toBe('1');
  });

  it('keeps the query when it replaces an unknown path', () => {
    window.history.replaceState(null, '', '/unknown?ref=mail');

    render(<RouteProbe />);

    expect(path()).toBe(ASK_PATH);
    expect(window.location.pathname).toBe('/');
    expect(window.location.search).toBe('?ref=mail');
  });
});
