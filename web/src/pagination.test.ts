import { describe, expect, it } from 'vitest';

import {
  clampPage,
  pageCount,
  pageItems,
  pageRange,
  parsePageParam,
} from './pagination';

describe('pageCount', () => {
  it('counts one page per pageSize items, at least one', () => {
    expect(pageCount(0, 20)).toBe(1);
    expect(pageCount(1, 20)).toBe(1);
    expect(pageCount(20, 20)).toBe(1);
    expect(pageCount(21, 20)).toBe(2);
    expect(pageCount(134, 20)).toBe(7);
  });
});

describe('clampPage', () => {
  it('keeps a page within the first and last page', () => {
    expect(clampPage(0, 7)).toBe(1);
    expect(clampPage(1, 7)).toBe(1);
    expect(clampPage(4, 7)).toBe(4);
    expect(clampPage(9, 7)).toBe(7);
    expect(clampPage(Number.NaN, 7)).toBe(1);
  });
});

describe('pageRange', () => {
  it('names the first and last item a page shows', () => {
    expect(pageRange(1, 609, 20)).toEqual({ first: 1, last: 20 });
    expect(pageRange(2, 609, 20)).toEqual({ first: 21, last: 40 });
    expect(pageRange(7, 134, 20)).toEqual({ first: 121, last: 134 });
    expect(pageRange(1, 6, 20)).toEqual({ first: 1, last: 6 });
  });
});

describe('parsePageParam', () => {
  it('reads a positive integer page out of the search', () => {
    expect(parsePageParam('')).toBe(1);
    expect(parsePageParam('?page=2')).toBe(2);
    expect(parsePageParam('?page=3&ref=mail')).toBe(3);
  });

  it('falls back to page 1 for a missing or invalid page', () => {
    expect(parsePageParam('?page=')).toBe(1);
    expect(parsePageParam('?page=0')).toBe(1);
    expect(parsePageParam('?page=-2')).toBe(1);
    expect(parsePageParam('?page=abc')).toBe(1);
    expect(parsePageParam('?page=2.5')).toBe(1);
    expect(parsePageParam('?ref=mail')).toBe(1);
  });
});

describe('pageItems', () => {
  it('shows the first and last page and the pages next to the current one', () => {
    expect(pageItems(2, 7)).toEqual([1, 2, 3, 'ellipsis', 7]);
    expect(pageItems(4, 8)).toEqual([1, 2, 3, 4, 5, 'ellipsis', 8]);
    expect(pageItems(1, 7)).toEqual([1, 2, 'ellipsis', 7]);
    expect(pageItems(7, 7)).toEqual([1, 'ellipsis', 6, 7]);
  });

  it('shows every page of a range that holds them all', () => {
    expect(pageItems(2, 4)).toEqual([1, 2, 3, 4]);
    expect(pageItems(1, 3)).toEqual([1, 2, 3]);
  });

  it('shows the page in a gap of exactly one instead of an ellipsis', () => {
    expect(pageItems(4, 6)).toEqual([1, 2, 3, 4, 5, 6]);
  });

  it('clamps a current page outside the range', () => {
    expect(pageItems(9, 7)).toEqual([1, 'ellipsis', 6, 7]);
    expect(pageItems(0, 7)).toEqual([1, 2, 'ellipsis', 7]);
  });
});
