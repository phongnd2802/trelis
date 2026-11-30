import { act, render, waitFor } from '@testing-library/react';
import { toast } from 'sonner';
import { describe, expect, it } from 'vitest';

import { Toaster } from './sonner';

describe('Toaster', () => {
  it('follows the app theme', async () => {
    localStorage.setItem('trelis.theme', 'dark');
    render(<Toaster />);

    act(() => {
      toast('Saved');
    });

    await waitFor(() =>
      expect(document.querySelector('[data-sonner-toaster]')).toHaveAttribute(
        'data-sonner-theme',
        'dark',
      ),
    );
  });
});
