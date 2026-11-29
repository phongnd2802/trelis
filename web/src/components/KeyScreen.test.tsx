import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { jsonResponse, stubFetch } from '../test/http';
import { KeyScreen } from './KeyScreen';

describe('KeyScreen', () => {
  it('shows a 401 and stores nothing', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse({ error: 'invalid API key' }, 401));
    const onAuthorized = vi.fn();
    const user = userEvent.setup();
    render(<KeyScreen onAuthorized={onAuthorized} />);

    await user.type(screen.getByLabelText('API key'), 'wrong');
    await user.click(screen.getByRole('button', { name: 'Continue' }));

    expect(await screen.findByRole('alert')).toHaveTextContent('invalid API key');
    expect(localStorage.getItem('trelis.apiKey')).toBeNull();
    expect(onAuthorized).not.toHaveBeenCalled();
  });

  it('stores a valid key and hands the Principal to the app', async () => {
    const principal = { id: 'principal-1', name: 'alice', operator: false, groups: [] };
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse(principal));
    const onAuthorized = vi.fn();
    const user = userEvent.setup();
    render(<KeyScreen onAuthorized={onAuthorized} />);

    await user.type(screen.getByLabelText('API key'), 'secret');
    await user.click(screen.getByRole('button', { name: 'Continue' }));

    await waitFor(() => expect(onAuthorized).toHaveBeenCalledWith('secret', principal));
    expect(localStorage.getItem('trelis.apiKey')).toBe('secret');
  });

  it('does not call the API for a blank key', async () => {
    const fetchMock = stubFetch();
    const onAuthorized = vi.fn();
    const user = userEvent.setup();
    render(<KeyScreen onAuthorized={onAuthorized} />);

    await user.click(screen.getByRole('button', { name: 'Continue' }));

    expect(fetchMock).not.toHaveBeenCalled();
    expect(screen.getByRole('alert')).toHaveTextContent('Enter an API key.');
  });
});
