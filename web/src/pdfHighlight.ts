import type { LayoutBBox, LayoutEntry } from './types';

/** LayoutPageBoxes is one PDF page a Chunk covers and its boxes on that page. */
export interface LayoutPageBoxes {
  page: number;
  boxes: LayoutEntry[];
}

/** PageTextItems is one PDF page's text-layer strings in reading order. */
export interface PageTextItems {
  page: number;
  items: { str: string }[];
}

/** PdfViewport is the part of pdf.js's PageViewport a layout box needs. */
export interface PdfViewport {
  /** viewBox is [xMin, yMin, xMax, yMax] in PDF user space. */
  viewBox: number[];
  /** transform maps a PDF user-space point to top-left viewport pixels. */
  transform: number[];
}

/** ViewportBox is a page-relative rectangle in CSS pixels. */
export interface ViewportBox {
  left: number;
  top: number;
  width: number;
  height: number;
}

/** PageItemRange is a character-precise match on one page. */
export interface PageItemRange {
  page: number;
  /** firstItem is the index of the item where the match starts. */
  firstItem: number;
  /** firstChar is the UTF-16 offset in firstItem's str where the match starts. */
  firstChar: number;
  /** lastItem is the index of the item where the match ends. */
  lastItem: number;
  /** lastChar is the UTF-16 offset just past the match in lastItem's str. */
  lastChar: number;
}

/**
 * pageLabel formats a Chunk's pages for a citation: one page is "p. 4",
 * consecutive pages share one range and separate runs are comma-separated,
 * as in "pp. 4-5, 7". No page is an empty label, so the caller can omit it.
 */
export function pageLabel(pages?: number[] | null): string | null {
  if (!pages || pages.length === 0) return null;
  const ordered = [...new Set(pages)].sort((left, right) => left - right);
  const runs: string[] = [];
  for (let index = 0; index < ordered.length; index += 1) {
    const first = ordered[index];
    let last = first;
    while (
      index + 1 < ordered.length &&
      ordered[index + 1] === last + 1
    ) {
      index += 1;
      last = ordered[index];
    }
    runs.push(first === last ? String(first) : `${first}–${last}`);
  }
  return `${ordered.length === 1 ? 'p.' : 'pp.'} ${runs.join(', ')}`;
}

/**
 * layoutBoxToViewport converts a Docling box to a page-relative CSS-pixel
 * rectangle through the pdf.js viewport transform. The box is first moved
 * from its coord_origin into PDF user space, using the page's viewBox for the
 * origin and height, and then all four corners go through the transform, so
 * page rotation, scale and a non-zero view origin are all honoured.
 */
export function layoutBoxToViewport(
  bbox: LayoutBBox,
  viewport: PdfViewport,
): ViewportBox {
  const [xMin, yMin] = viewport.viewBox;
  const yMax = viewport.viewBox[3];
  const left = xMin + Math.min(bbox.l, bbox.r);
  const right = xMin + Math.max(bbox.l, bbox.r);
  const topDown = Math.min(bbox.t, bbox.b);
  const bottomDown = Math.max(bbox.t, bbox.b);
  const origin = (bbox.coord_origin || 'TOPLEFT').toUpperCase();
  const bottom =
    origin === 'BOTTOMLEFT' ? yMin + topDown : yMax - bottomDown;
  const top = origin === 'BOTTOMLEFT' ? yMin + bottomDown : yMax - topDown;

  const corners = [
    applyTransform(left, bottom, viewport.transform),
    applyTransform(right, bottom, viewport.transform),
    applyTransform(left, top, viewport.transform),
    applyTransform(right, top, viewport.transform),
  ];
  const xs = corners.map(([x]) => x);
  const ys = corners.map(([, y]) => y);
  const viewLeft = Math.min(...xs);
  const viewTop = Math.min(...ys);
  return {
    left: viewLeft,
    top: viewTop,
    width: Math.max(...xs) - viewLeft,
    height: Math.max(...ys) - viewTop,
  };
}

/** applyTransform maps one PDF point through a pdf.js viewport transform. */
function applyTransform(
  x: number,
  y: number,
  [a, b, c, d, e, f]: number[],
): [number, number] {
  return [a * x + c * y + e, b * x + d * y + f];
}

/**
 * layoutBoxesForChunk selects the layout entries whose [start, end) overlaps
 * the Chunk's rune range, grouped by page and ordered by page number.
 */
export function layoutBoxesForChunk(
  layout: LayoutEntry[],
  start: number,
  end: number,
): LayoutPageBoxes[] {
  const byPage = new Map<number, LayoutEntry[]>();
  for (const entry of layout) {
    if (entry.end <= start || entry.start >= end || entry.page < 1) continue;
    const boxes = byPage.get(entry.page);
    if (boxes) boxes.push(entry);
    else byPage.set(entry.page, [entry]);
  }
  return [...byPage.entries()]
    .sort(([left], [right]) => left - right)
    .map(([page, boxes]) => ({ page, boxes }));
}

/** MIN_MATCH_RATIO is the share of the Chunk's normalized text a match must cover. */
const MIN_MATCH_RATIO = 0.8;
/** MAX_SPAN_RATIO is how far past the Chunk's length a head+tail match may reach. */
const MAX_SPAN_RATIO = 1.2;
/** MAX_HEAD_OCCURRENCES caps the first-word occurrences the anchor search tries. */
const MAX_HEAD_OCCURRENCES = 24;
/** MAX_HEAD_CANDIDATES caps the shorter heads tried at one occurrence. */
const MAX_HEAD_CANDIDATES = 6;
/** MAX_TAIL_CANDIDATES caps the tails tried at one head. */
const MAX_TAIL_CANDIDATES = 64;
/** WORD is the character class that makes a word, for anchor boundaries. */
const WORD = /[\p{L}\p{N}]/u;

/**
 * matchChunkInText finds a Chunk's text in a PDF's text layer, the way a
 * viewer's Find does. Both sides are NFKC-normalized, whitespace-collapsed,
 * stripped of Markdown on the Chunk side and compared without hyphens or soft
 * hyphens, so "infor-"/"mation" and "well-"/"known" both match. An exact
 * normalized match wins; otherwise the longest head and tail anchors at word
 * boundaries name the match. The anchors must cover at least 80% of the
 * Chunk's normalized characters, and the page span from head to tail may not
 * exceed 1.2x the Chunk's length, so a short coincidental word does not
 * highlight pages of unrelated text. The search is bounded: the first word's
 * occurrences are capped, and each tail is looked for only in a window of at
 * most 1.2x the Chunk's length after the head.
 */
export function matchChunkInText(
  chunkContent: string,
  pages: PageTextItems[],
): PageItemRange[] | null {
  const chunk = normalizeChunk(chunkContent);
  if (chunk.length === 0) return null;
  const page = buildPageText(pages);
  if (page.text.length === 0) return null;

  const exact = page.text.indexOf(chunk);
  if (exact >= 0) {
    return rangesFor(exact, exact + chunk.length, page);
  }

  const anchored = anchoredRange(page.text, chunk);
  if (!anchored) return null;
  return rangesFor(anchored.start, anchored.end, page);
}

/** MAX_HEAD_SCAN caps occurrences examined even when none are word hits. */
const MAX_HEAD_SCAN = 256;

/** anchoredRange finds a head and tail anchor pair, or null. */
function anchoredRange(
  text: string,
  chunk: string,
): { start: number; end: number } | null {
  const minimum = Math.ceil(chunk.length * MIN_MATCH_RATIO);
  const maxSpan = Math.ceil(chunk.length * MAX_SPAN_RATIO);
  const firstWordEnd = chunk.indexOf(' ');
  const firstWord =
    firstWordEnd === -1 ? chunk : chunk.slice(0, firstWordEnd);
  if (firstWord.length === 0) return null;

  let occurrence = text.indexOf(firstWord);
  let tried = 0;
  let scanned = 0;
  while (
    occurrence >= 0 &&
    tried < MAX_HEAD_OCCURRENCES &&
    scanned < MAX_HEAD_SCAN
  ) {
    scanned += 1;
    if (
      wordStart(text, occurrence) &&
      wordEnd(text, occurrence + firstWord.length)
    ) {
      tried += 1;
      const prefix = longestCommonPrefix(text, occurrence, chunk);
      const heads = headBoundaries(chunk, prefix);
      for (const headEnd of heads.slice(0, MAX_HEAD_CANDIDATES)) {
        const head = chunk.slice(0, headEnd);
        if (head.length === 0) continue;
        if (!wordEnd(text, occurrence + head.length)) continue;
        if (head.length >= minimum) {
          return { start: occurrence, end: occurrence + head.length };
        }

        const windowStart = occurrence + head.length;
        const windowEnd = Math.min(text.length, occurrence + maxSpan);
        if (windowStart >= windowEnd) continue;
        const window = text.slice(windowStart, windowEnd);
        let tails = 0;
        for (
          let tailStart = headEnd + 1;
          tailStart < chunk.length;
          tailStart += 1
        ) {
          if (chunk[tailStart - 1] !== ' ') continue;
          const tail = chunk.slice(tailStart);
          if (head.length + tail.length < minimum) break;
          tails += 1;
          if (tails > MAX_TAIL_CANDIDATES) break;
          const relative = window.indexOf(tail);
          if (relative < 0) continue;
          const found = windowStart + relative;
          if (
            !wordStart(text, found) ||
            !wordEnd(text, found + tail.length)
          ) {
            continue;
          }
          return { start: occurrence, end: found + tail.length };
        }
      }
    }
    occurrence = text.indexOf(firstWord, occurrence + 1);
  }
  return null;
}

/** headBoundaries lists word-boundary head ends at or below prefix, longest first. */
function headBoundaries(chunk: string, prefix: number): number[] {
  const ends: number[] = [];
  for (let end = Math.min(prefix, chunk.length); end > 0; end -= 1) {
    if (end === chunk.length || chunk[end] === ' ') ends.push(end);
  }
  return ends;
}

/** longestCommonPrefix counts the characters chunk and text share from at. */
function longestCommonPrefix(text: string, at: number, chunk: string): number {
  let length = 0;
  while (length < chunk.length && text[at + length] === chunk[length]) {
    length += 1;
  }
  return length;
}

/** wordStart reports whether index begins a word in text. */
function wordStart(text: string, index: number): boolean {
  return index <= 0 || !WORD.test(text[index - 1]);
}

/** wordEnd reports whether index ends a word in text. */
function wordEnd(text: string, index: number): boolean {
  return index >= text.length || !WORD.test(text[index]);
}

/** rangesFor maps a normalized character range back to item ranges. */
function rangesFor(
  start: number,
  end: number,
  page: PageText,
): PageItemRange[] | null {
  const ranges: PageItemRange[] = [];
  for (let index = start; index < end; index += 1) {
    const pageNumber = page.pageOf[index];
    const item = page.itemOf[index];
    if (pageNumber === undefined) continue;
    const last = ranges[ranges.length - 1];
    if (last && last.page === pageNumber) {
      last.lastItem = item;
      last.lastChar = page.endOf[index];
    } else {
      ranges.push({
        page: pageNumber,
        firstItem: item,
        firstChar: page.startOf[index],
        lastItem: item,
        lastChar: page.endOf[index],
      });
    }
  }
  return ranges.length > 0 ? ranges : null;
}

/** PageText is the normalized page text with its source map in parallel arrays. */
interface PageText {
  text: string;
  pageOf: number[];
  itemOf: number[];
  startOf: number[];
  endOf: number[];
}

/** buildPageText joins every page's items, remembering each character's source. */
function buildPageText(pages: PageTextItems[]): PageText {
  const chars: string[] = [];
  const pageOf: number[] = [];
  const itemOf: number[] = [];
  const startOf: number[] = [];
  const endOf: number[] = [];
  let joinNext = false;
  for (const page of pages) {
    page.items.forEach((item, itemIndex) => {
      joinNext = appendItem(
        chars,
        pageOf,
        itemOf,
        startOf,
        endOf,
        page.page,
        itemIndex,
        item.str,
        joinNext,
      );
    });
  }
  return { text: chars.join(''), pageOf, itemOf, startOf, endOf };
}

/**
 * appendItem appends one text-layer item to the normalized page text and
 * returns whether the item ends in a hyphen that joins the next item. NFKC is
 * applied per base character and its combining marks so each normalized
 * character keeps a range back into the item's own str; a hyphen and the
 * whitespace after it are dropped, and a separator space is inserted between
 * items that are not joined by one.
 */
function appendItem(
  chars: string[],
  pageOf: number[],
  itemOf: number[],
  startOf: number[],
  endOf: number[],
  page: number,
  item: number,
  str: string,
  joinNext: boolean,
): boolean {
  let needsSeparator = !joinNext && chars.length > 0;
  let pendingSpaceStart = -1;
  let pendingSpaceEnd = -1;
  let pendingHyphen = false;
  let produced = false;

  const emit = (ch: string, start: number, end: number): void => {
    chars.push(ch);
    pageOf.push(page);
    itemOf.push(item);
    startOf.push(start);
    endOf.push(end);
  };
  const flushSpace = (start: number, end: number): void => {
    if (chars.length > 0 && chars[chars.length - 1] !== ' ') {
      if (pendingSpaceStart >= 0) emit(' ', pendingSpaceStart, pendingSpaceEnd);
      else if (needsSeparator) emit(' ', start, end);
    }
    pendingSpaceStart = -1;
    pendingSpaceEnd = -1;
    needsSeparator = false;
  };

  for (const segment of sourceSegments(str)) {
    const start = segment.start;
    const end = segment.end;
    for (const ch of normalizeSegment(segment)) {
      if (ch === '-' || ch === '\u00ad') {
        if (pendingSpaceStart >= 0) flushSpace(start, end);
        pendingHyphen = true;
        continue;
      }
      if (isWhitespace(ch)) {
        if (!pendingHyphen && pendingSpaceStart < 0) {
          pendingSpaceStart = start;
          pendingSpaceEnd = end;
        }
        continue;
      }
      if (pendingHyphen) {
        pendingHyphen = false;
        pendingSpaceStart = -1;
        pendingSpaceEnd = -1;
        needsSeparator = false;
      } else if (pendingSpaceStart >= 0 || needsSeparator) {
        flushSpace(start, end);
      }
      emit(ch, start, end);
      produced = true;
    }
  }
  return pendingHyphen || (joinNext && !produced);
}

/** SourceSegment is a base character plus its combining marks, with source offsets. */
interface SourceSegment {
  text: string;
  start: number;
  end: number;
  ascii: boolean;
}

/** sourceSegments groups a string by base character and its combining marks. */
function sourceSegments(text: string): SourceSegment[] {
  const segments: SourceSegment[] = [];
  let offset = 0;
  for (const char of text) {
    const start = offset;
    offset += char.length;
    const last = segments[segments.length - 1];
    if (last && isCombiningMark(char)) {
      last.text += char;
      last.end = offset;
      last.ascii = false;
    } else {
      segments.push({
        text: char,
        start,
        end: offset,
        ascii: char.charCodeAt(0) < 0x80,
      });
    }
  }
  return segments;
}

/** isCombiningMark reports whether char is a Unicode combining mark. */
function isCombiningMark(char: string): boolean {
  return char > '\x7f' && /\p{M}/u.test(char);
}

/** normalizeSegment applies NFKC to one base + marks segment. */
function normalizeSegment(segment: SourceSegment): string {
  return segment.ascii ? segment.text : segment.text.normalize('NFKC');
}

/** isWhitespace reports whether one normalized character is whitespace. */
function isWhitespace(ch: string): boolean {
  if (
    ch === ' ' ||
    ch === '\t' ||
    ch === '\n' ||
    ch === '\r' ||
    ch === '\f'
  ) {
    return true;
  }
  return ch > '\x7f' && /\s/u.test(ch);
}

/**
 * normalizeChunk is the Chunk side of the comparison: Markdown syntax, NFKC,
 * whitespace and hyphens are stripped the same way as the page text.
 */
function normalizeChunk(markdown: string): string {
  const chars: string[] = [];
  let pendingSpace = false;
  let pendingHyphen = false;
  for (const segment of sourceSegments(stripMarkdown(markdown))) {
    for (const ch of normalizeSegment(segment)) {
      if (ch === '-' || ch === '\u00ad') {
        if (
          pendingSpace &&
          chars.length > 0 &&
          chars[chars.length - 1] !== ' '
        ) {
          chars.push(' ');
        }
        pendingSpace = false;
        pendingHyphen = true;
        continue;
      }
      if (/\s/u.test(ch)) {
        if (!pendingHyphen) pendingSpace = true;
        continue;
      }
      if (pendingHyphen) {
        pendingHyphen = false;
      } else if (
        pendingSpace &&
        chars.length > 0 &&
        chars[chars.length - 1] !== ' '
      ) {
        chars.push(' ');
      }
      pendingSpace = false;
      chars.push(ch);
    }
  }
  return chars.join('').trim();
}

/** stripMarkdown drops Markdown syntax, keeping the words a reader sees. */
function stripMarkdown(markdown: string): string {
  return markdown
    .replace(/^```[^\n]*$/gm, '')
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]*)\]\[[^\]]*\]/g, '$1')
    .replace(/\[\^[^\]]*\]/g, '')
    .replace(/<[^>]*>/g, '')
    .replace(/^\s{0,3}#{1,6}\s+/gm, '')
    .replace(/^\s{0,3}>\s?/gm, '')
    .replace(/^\s*(?:[-*+]|\d+[.)])\s+/gm, '')
    .replace(/^\s*\|?[\s:|-]+\|?\s*$/gm, '')
    .replace(/\|/g, ' ')
    .replace(/(\*\*|__)(.*?)\1/g, '$2')
    .replace(/(\*|_)(.*?)\1/g, '$2')
    .replace(/~~(.*?)~~/g, '$1')
    .replace(/`+([^`]*)`+/g, '$1')
    .replace(/\\([\\`*_{}[\]()#+\-.!|>])/g, '$1');
}
