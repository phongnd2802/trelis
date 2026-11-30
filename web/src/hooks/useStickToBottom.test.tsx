import { fireEvent, render, screen } from '@testing-library/react';
import { useRef } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { useStickToBottom } from './useStickToBottom';

function Probe({ revision, reset }: { revision: string; reset: string }) {
  const ref = useRef<HTMLDivElement>(null);
  useStickToBottom(ref, revision, reset);
  return <div data-testid="scroller" ref={ref} />;
}

function stubScroller() {
  const element = screen.getByTestId('scroller');
  let scrollTop = 0;
  Object.defineProperties(element, {
    scrollHeight: { configurable: true, value: 1000 },
    clientHeight: { configurable: true, value: 400 },
    scrollTop: {
      configurable: true,
      get: () => scrollTop,
      set: (value: number) => {
        scrollTop = value;
      },
    },
  });
  return {
    scrollTo: vi.mocked(HTMLElement.prototype.scrollTo),
    setScrollTop(value: number) {
      scrollTop = value;
    },
    scroll() {
      fireEvent.scroll(element);
    },
  };
}

function stubReducedMotion() {
  vi.stubGlobal(
    'matchMedia',
    vi.fn((query: string) => ({
      matches: query.includes('prefers-reduced-motion'),
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })),
  );
}

describe('useStickToBottom', () => {
  beforeEach(() => {
    vi.spyOn(HTMLElement.prototype, 'scrollTo').mockImplementation(() => {});
  });

  it('follows new content while the reader is at the bottom', () => {
    const { rerender } = render(<Probe revision="one" reset="turn-1" />);
    const scroller = stubScroller();
    scroller.scrollTo.mockClear();
    scroller.setScrollTop(600);
    scroller.scroll();

    rerender(<Probe revision="two" reset="turn-1" />);

    expect(scroller.scrollTo).toHaveBeenCalledWith({ top: 1000, behavior: 'auto' });
  });

  it('stops following after the reader scrolls up', () => {
    const { rerender } = render(<Probe revision="one" reset="turn-1" />);
    const scroller = stubScroller();
    scroller.scrollTo.mockClear();
    scroller.setScrollTop(0);
    scroller.scroll();

    rerender(<Probe revision="two" reset="turn-1" />);

    expect(scroller.scrollTo).not.toHaveBeenCalled();
  });

  it('follows again once the reader returns to the bottom', () => {
    const { rerender } = render(<Probe revision="one" reset="turn-1" />);
    const scroller = stubScroller();
    scroller.scrollTo.mockClear();
    scroller.setScrollTop(0);
    scroller.scroll();
    rerender(<Probe revision="two" reset="turn-1" />);
    expect(scroller.scrollTo).not.toHaveBeenCalled();

    scroller.setScrollTop(600);
    scroller.scroll();
    rerender(<Probe revision="three" reset="turn-1" />);

    expect(scroller.scrollTo).toHaveBeenCalledWith({ top: 1000, behavior: 'auto' });
  });

  it('returns to the bottom when a new question starts', () => {
    const { rerender } = render(<Probe revision="one" reset="turn-1" />);
    const scroller = stubScroller();
    scroller.scrollTo.mockClear();
    scroller.setScrollTop(0);
    scroller.scroll();

    rerender(<Probe revision="two" reset="turn-1,turn-2" />);

    expect(scroller.scrollTo).toHaveBeenCalledWith({ top: 1000, behavior: 'smooth' });
  });

  it('keeps following through the smooth scroll a new question emits', () => {
    const { rerender } = render(<Probe revision="one" reset="turn-1" />);
    const scroller = stubScroller();
    scroller.scrollTo.mockClear();

    rerender(<Probe revision="two" reset="turn-1,turn-2" />);
    scroller.setScrollTop(300);
    scroller.scroll();
    rerender(<Probe revision="three" reset="turn-1,turn-2" />);

    expect(scroller.scrollTo).toHaveBeenCalledWith({ top: 1000, behavior: 'auto' });
  });

  it('stops following when the reader scrolls up during the smooth reset', () => {
    const { rerender } = render(<Probe revision="one" reset="turn-1" />);
    const scroller = stubScroller();
    scroller.scrollTo.mockClear();

    rerender(<Probe revision="two" reset="turn-1,turn-2" />);
    scroller.setScrollTop(200);
    scroller.scroll();
    scroller.setScrollTop(100);
    scroller.scroll();
    rerender(<Probe revision="three" reset="turn-1,turn-2" />);

    expect(scroller.scrollTo).toHaveBeenCalledTimes(1);
  });

  it('scrolls instantly when the reader prefers reduced motion', () => {
    stubReducedMotion();
    const { rerender } = render(<Probe revision="one" reset="turn-1" />);
    const scroller = stubScroller();
    scroller.scrollTo.mockClear();

    rerender(<Probe revision="two" reset="turn-1,turn-2" />);

    expect(scroller.scrollTo).toHaveBeenCalledWith({ top: 1000, behavior: 'auto' });
  });
});
