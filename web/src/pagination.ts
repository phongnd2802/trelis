/** PageItem is one entry in a pager: a page number or a skipped range. */
export type PageItem = number | 'ellipsis';

/** pageCount returns how many pages total items fill, at least one. */
export function pageCount(total: number, pageSize: number): number {
  if (total <= 0) return 1;
  return Math.ceil(total / pageSize);
}

/** clampPage keeps page within the first and last page of count. */
export function clampPage(page: number, count: number): number {
  if (!Number.isFinite(page)) return 1;
  return Math.min(Math.max(1, Math.trunc(page)), Math.max(1, count));
}

/**
 * parsePageParam reads a positive integer page out of a URL search, and page
 * 1 when page is missing or not a positive integer.
 */
export function parsePageParam(search: string): number {
  const raw = new URLSearchParams(search).get('page');
  if (raw === null || !/^\d+$/.test(raw)) return 1;
  const page = Number(raw);
  return Number.isSafeInteger(page) && page >= 1 ? page : 1;
}

/**
 * pageItems returns the page numbers a pager shows: always the first and last
 * page and the pages next to current, with a skipped range as 'ellipsis'. A
 * gap of exactly one page shows that page number.
 */
export function pageItems(current: number, count: number): PageItem[] {
  const pages = Math.max(1, count);
  const active = clampPage(current, pages);
  const shown = [...new Set([1, pages, active - 1, active, active + 1])]
    .filter((page) => page >= 1 && page <= pages)
    .sort((a, b) => a - b);

  const items: PageItem[] = [];
  for (const [index, page] of shown.entries()) {
    if (index > 0) {
      const gap = page - shown[index - 1];
      if (gap === 2) items.push(page - 1);
      else if (gap > 2) items.push('ellipsis');
    }
    items.push(page);
  }
  return items;
}

/** pageRange returns the first and last ordinal of the items on one page. */
export function pageRange(
  page: number,
  total: number,
  pageSize: number,
): { first: number; last: number } {
  return {
    first: (page - 1) * pageSize + 1,
    last: Math.min(page * pageSize, total),
  };
}
