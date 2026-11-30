import { useEffect, useRef, type RefObject } from 'react';

// A reader this close to the bottom still counts as following the answer.
const BOTTOM_THRESHOLD = 48;
const REDUCED_MOTION = '(prefers-reduced-motion: reduce)';

function isAtBottom(element: HTMLElement): boolean {
  return (
    element.scrollHeight - element.scrollTop - element.clientHeight <=
    BOTTOM_THRESHOLD
  );
}

/**
 * useStickToBottom keeps a scroll container pinned to its bottom while the
 * reader is there. A change to revision follows new content, scrolling up
 * stops following until the reader returns to the bottom, and a change to
 * reset (a new question) always returns to the bottom.
 */
export function useStickToBottom(
  ref: RefObject<HTMLElement | null>,
  revision: unknown,
  reset: unknown,
): void {
  const following = useRef(true);
  const previousReset = useRef(reset);
  const programmatic = useRef(false);
  const settle = useRef<ReturnType<typeof setTimeout> | null>(null);
  const lastScrollTop = useRef(0);

  function scrollToBottom(element: HTMLElement, smooth: boolean): void {
    const reduceMotion = window.matchMedia(REDUCED_MOTION).matches;
    if (!smooth || reduceMotion) {
      element.scrollTo({ top: element.scrollHeight, behavior: 'auto' });
      return;
    }

    // A smooth scroll emits its own scroll events on the way down; they must
    // not look like the reader scrolling up and stop following.
    programmatic.current = true;
    if (settle.current) clearTimeout(settle.current);
    settle.current = setTimeout(() => {
      programmatic.current = false;
      settle.current = null;
    }, 1000);
    element.scrollTo({ top: element.scrollHeight, behavior: 'smooth' });
  }

  useEffect(() => {
    const element = ref.current;
    if (!element) return;

    const onScroll = () => {
      const current = element.scrollTop;
      const movedUp = current < lastScrollTop.current;
      lastScrollTop.current = current;
      if (movedUp) {
        following.current = false;
        return;
      }
      if (programmatic.current) return;
      following.current = isAtBottom(element);
    };
    lastScrollTop.current = element.scrollTop;
    element.addEventListener('scroll', onScroll, { passive: true });
    return () => element.removeEventListener('scroll', onScroll);
  }, [ref]);

  useEffect(
    () => () => {
      if (settle.current) clearTimeout(settle.current);
    },
    [],
  );

  useEffect(() => {
    const element = ref.current;
    if (!element) return;

    if (previousReset.current !== reset) {
      previousReset.current = reset;
      following.current = true;
      lastScrollTop.current = element.scrollTop;
      scrollToBottom(element, true);
      return;
    }
    if (following.current) scrollToBottom(element, false);
  }, [ref, revision, reset]);
}
