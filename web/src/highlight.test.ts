import { describe, expect, it } from 'vitest';

import { runeRangeToUtf16 } from './highlight';

describe('runeRangeToUtf16', () => {
  it('returns the same offsets for ASCII text', () => {
    const text = 'The quick brown fox';

    expect(
      runeRangeToUtf16(text, { start: 4, end: 9, content: 'quick' }),
    ).toEqual({
      start: 4,
      end: 9,
    });
  });

  it('counts an emoji as one rune and two UTF-16 code units', () => {
    const text = '😀 smile';

    expect(
      runeRangeToUtf16(text, { start: 0, end: 1, content: '😀' }),
    ).toEqual({ start: 0, end: 2 });
    expect(
      runeRangeToUtf16(text, { start: 2, end: 7, content: 'smile' }),
    ).toEqual({
      start: 3,
      end: 8,
    });
  });

  it('counts an astral letter as one rune and two UTF-16 code units', () => {
    const text = 'a𐐷b';

    expect(
      runeRangeToUtf16(text, { start: 1, end: 2, content: '𐐷' }),
    ).toEqual({ start: 1, end: 3 });
    expect(
      runeRangeToUtf16(text, { start: 2, end: 3, content: 'b' }),
    ).toEqual({ start: 3, end: 4 });
  });

  it('counts each combining mark in decomposed Vietnamese as its own rune', () => {
    const text = 'Tie\u0302\u0301ng Vie\u0302\u0323t';

    expect(
      runeRangeToUtf16(text, {
        start: 8,
        end: 14,
        content: 'Vie\u0302\u0323t',
      }),
    ).toEqual({
      start: 8,
      end: 14,
    });
  });

  it('returns null when the range does not fit the text', () => {
    const text = 'short';

    expect(
      runeRangeToUtf16(text, { start: 0, end: 6, content: 'shorts' }),
    ).toBeNull();
    expect(
      runeRangeToUtf16(text, { start: 6, end: 7, content: 'x' }),
    ).toBeNull();
    expect(
      runeRangeToUtf16(text, { start: -1, end: 2, content: 'sh' }),
    ).toBeNull();
    expect(
      runeRangeToUtf16(text, { start: 3, end: 2, content: '' }),
    ).toBeNull();
    expect(
      runeRangeToUtf16(text, { start: 0.5, end: 2, content: 'sh' }),
    ).toBeNull();
  });

  it('returns null when the text at the offsets is not the Chunk content', () => {
    const text = 'The current text';

    expect(
      runeRangeToUtf16(text, { start: 4, end: 11, content: 'old text' }),
    ).toBeNull();
  });
});