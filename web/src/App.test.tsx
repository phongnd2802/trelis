import { act, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { App } from './App';
import { jsonResponse, stubFetch } from './test/http';
import { stubSystemTheme } from './test/ui';

const principal = { id: 'principal-1', name: 'alice', operator: false, groups: [] };

function stubAppFetch(me: Response) {
  const fetchMock = stubFetch();
  fetchMock.mockImplementation((input: unknown) => {
    const url = String(input);
    if (url === '/api/me') return Promise.resolve(me);
    if (url.startsWith('/api/documents?page=')) {
      return Promise.resolve(jsonResponse({ success: true, data: [], total: 0 }));
    }
    return Promise.reject(new Error(`unexpected fetch: ${url}`));
  });
  return fetchMock;
}

describe('App', () => {
  it('shows the Ask screen after a valid key and clears it on sign out', async () => {
    stubAppFetch(jsonResponse(principal));
    const user = userEvent.setup();
    render(<App />);

    await user.type(screen.getByLabelText('API key'), 'secret');
    await user.click(screen.getByRole('button', { name: 'Continue' }));

    expect(await screen.findByText('alice')).toBeInTheDocument();
    expect(localStorage.getItem('trelis.apiKey')).toBe('secret');

    await user.click(screen.getByRole('button', { name: 'Sign out' }));

    expect(await screen.findByLabelText('API key')).toBeInTheDocument();
    expect(localStorage.getItem('trelis.apiKey')).toBeNull();
  });

  it('restores a stored key', async () => {
    localStorage.setItem('trelis.apiKey', 'secret');
    stubAppFetch(jsonResponse(principal));
    render(<App />);

    expect(await screen.findByText('alice')).toBeInTheDocument();
  });

  it('drops a stored key that the API rejects', async () => {
    localStorage.setItem('trelis.apiKey', 'stale');
    stubAppFetch(jsonResponse({ error: 'invalid API key' }, 401));
    render(<App />);

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Your API key is no longer valid. Enter it again.',
    );
    expect(localStorage.getItem('trelis.apiKey')).toBeNull();
  });

  it('follows the system theme on the key screen', () => {
    const system = stubSystemTheme(false);
    render(<App />);

    expect(screen.getByLabelText('API key')).toBeInTheDocument();
    expect(document.documentElement).not.toHaveClass('dark');

    act(() => system.setDark(true));

    expect(document.documentElement).toHaveClass('dark');
  });
});
