import type { ChunkHighlight } from './types';

/** Utf16Range is a half-open range in UTF-16 code units, as JS indexes text. */
export interface Utf16Range {
  start: number;
  end: number;
}

/** CHUNK_HIGHLIGHT_CLASS styles a cited Chunk's mark in light and dark. */
export const CHUNK_HIGHLIGHT_CLASS =
  'rounded-sm bg-yellow-200/70 text-inherit dark:bg-yellow-500/30';

/**
 * runeRangeToUtf16 converts a Chunk's rune offsets into the UTF-16 offsets a
 * JS string uses. Rune offsets count Unicode code points, as Postgres and Go
 * do, so an astral character counts once there but twice in UTF-16. It
 * returns null when the range does not fit text or when the text at the range
 * is not content, which means the stored offsets are stale.
 */
export function runeRangeToUtf16(
  text: string,
  highlight: ChunkHighlight,
): Utf16Range | null {
  const { start, end, content } = highlight;
  if (
    !Number.isInteger(start) ||
    !Number.isInteger(end) ||
    start < 0 ||
    end < start
  ) {
    return null;
  }

  let utf16Start = -1;
  let utf16End = -1;
  let utf16 = 0;
  let rune = 0;

  if (start === 0) utf16Start = 0;
  if (end === 0) utf16End = 0;

  for (const character of text) {
    if (rune === start) utf16Start = utf16;
    utf16 += character.length;
    rune += 1;
    if (rune === end) {
      utf16End = utf16;
      break;
    }
  }

  if (utf16Start < 0 || utf16End < 0) return null;
  if (text.slice(utf16Start, utf16End) !== content) return null;
  return { start: utf16Start, end: utf16End };
}
