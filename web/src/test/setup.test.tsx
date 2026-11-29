import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { HoverCard, HoverCardContent, HoverCardTrigger } from '@/components/ui/hover-card';

// The two tests run in order: the first leaves the timer Radix HoverCard
// orphans on a click, and the second checks it never ran after the first test
// finished. After a file's last test such a timer used to run once jsdom was
// gone and fail the whole run with "window is not defined".
describe('test setup', () => {
  const onOpenChange = vi.fn();
  let finishedAt = 0;

  it('a click on a hover card trigger starts open timers', async () => {
    const user = userEvent.setup();
    render(
      // Controlled and kept closed, so every timer that fires calls
      // onOpenChange, even once the card is unmounted.
      <HoverCard open={false} openDelay={200} closeDelay={100} onOpenChange={onOpenChange}>
        <HoverCardTrigger asChild>
          <button type="button">Source 1</button>
        </HoverCardTrigger>
        <HoverCardContent>Preview</HoverCardContent>
      </HoverCard>,
    );

    // pointerenter and focus each start an open timer; Radix keeps one id.
    await user.click(screen.getByRole('button', { name: 'Source 1' }));
    finishedAt = Date.now();
  });

  it('clears the timers a finished test left behind', async () => {
    const calls = onOpenChange.mock.invocationCallOrder.length;
    await new Promise((resolve) => setTimeout(resolve, 400));

    expect(finishedAt).toBeGreaterThan(0);
    expect(onOpenChange.mock.invocationCallOrder.length).toBe(calls);
  });
});
