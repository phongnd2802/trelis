import { act, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { stubSystemTheme } from './test/ui';
import { useTheme } from './theme';

function Probe() {
  const { theme, resolvedTheme, setTheme } = useTheme();
  return (
    <div>
      <span data-testid="choice">{theme}</span>
      <span data-testid="resolved">{resolvedTheme}</span>
      <button type="button" onClick={() => setTheme('system')}>System</button>
      <button type="button" onClick={() => setTheme('light')}>Light</button>
      <button type="button" onClick={() => setTheme('dark')}>Dark</button>
    </div>
  );
}

function renderTheme() {
  return render(<Probe />);
}

describe('useTheme', () => {
  it('follows the system theme until a choice is made', () => {
    const system = stubSystemTheme(true);
    renderTheme();

    expect(screen.getByTestId('choice')).toHaveTextContent('system');
    expect(screen.getByTestId('resolved')).toHaveTextContent('dark');
    expect(document.documentElement).toHaveClass('dark');

    act(() => system.setDark(false));

    expect(screen.getByTestId('resolved')).toHaveTextContent('light');
    expect(document.documentElement).not.toHaveClass('dark');
  });

  it('applies and stores a chosen theme', async () => {
    stubSystemTheme(false);
    const user = userEvent.setup();
    renderTheme();

    await user.click(screen.getByRole('button', { name: 'Dark' }));
    expect(document.documentElement).toHaveClass('dark');
    expect(localStorage.getItem('trelis.theme')).toBe('dark');

    await user.click(screen.getByRole('button', { name: 'Light' }));
    expect(document.documentElement).not.toHaveClass('dark');
    expect(localStorage.getItem('trelis.theme')).toBe('light');
  });

  it('restores a stored choice', () => {
    localStorage.setItem('trelis.theme', 'dark');
    stubSystemTheme(false);
    renderTheme();

    expect(screen.getByTestId('choice')).toHaveTextContent('dark');
    expect(screen.getByTestId('resolved')).toHaveTextContent('dark');
    expect(document.documentElement).toHaveClass('dark');
  });

  it('keeps working when storage throws', async () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('storage blocked');
    });
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('storage blocked');
    });
    stubSystemTheme(false);
    const user = userEvent.setup();
    renderTheme();

    expect(screen.getByTestId('choice')).toHaveTextContent('system');

    await user.click(screen.getByRole('button', { name: 'Dark' }));

    expect(document.documentElement).toHaveClass('dark');
  });
});
