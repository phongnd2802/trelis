import { useEffect, useRef, type RefObject } from 'react';

import type { Utf16Range } from '../highlight';

/**
 * useScrollToFirstHighlight scrolls the first marked Chunk inside ref into
 * view once per range. It does nothing without a highlight or before the mark
 * renders.
 */
export function useScrollToFirstHighlight(
  ref: RefObject<HTMLElement | null>,
  highlight?: Utf16Range,
): void {
  const scrolledHighlight = useRef<string | null>(null);

  useEffect(() => {
    if (!highlight) return;
    const key = `${highlight.start}:${highlight.end}`;
    if (scrolledHighlight.current === key) return;
    const mark = ref.current?.querySelector<HTMLElement>(
      '[data-chunk-highlight]',
    );
    if (!mark) return;
    scrolledHighlight.current = key;
    mark.scrollIntoView?.({ block: 'center' });
  }, [highlight, ref]);
}