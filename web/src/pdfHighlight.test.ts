import { describe, expect, it } from 'vitest';

import {
  layoutBoxToViewport,
  layoutBoxesForChunk,
  matchChunkInText,
  pageLabel,
  type PageTextItems,
  type PdfViewport,
} from './pdfHighlight';
import type { LayoutBBox, LayoutEntry } from './types';

const box: LayoutBBox = {
  l: 0,
  t: 0,
  r: 10,
  b: 10,
  coord_origin: 'TOPLEFT',
};

const UNROTATED: PdfViewport = {
  viewBox: [0, 0, 612, 792],
  transform: [1, 0, 0, -1, 0, 792],
};
const OFFSET_VIEW: PdfViewport = {
  viewBox: [10, 20, 622, 812],
  transform: [1, 0, 0, -1, -10, 812],
};
const ROTATED_90: PdfViewport = {
  viewBox: [0, 0, 612, 792],
  transform: [0, 1, 1, 0, 0, 0],
};
const SCALED_2: PdfViewport = {
  viewBox: [0, 0, 612, 792],
  transform: [2, 0, 0, -2, 0, 1584],
};

function entry(start: number, end: number, page: number): LayoutEntry {
  return { start, end, page, bbox: box };
}

function page(pageNumber: number, strings: string[]): PageTextItems {
  return { page: pageNumber, items: strings.map((str) => ({ str })) };
}

describe('pageLabel', () => {
  it('formats one page, a run and separate pages with an en dash', () => {
    expect(pageLabel()).toBeNull();
    expect(pageLabel(null)).toBeNull();
    expect(pageLabel([])).toBeNull();
    expect(pageLabel([4])).toBe('p. 4');
    expect(pageLabel([4, 5])).toBe('pp. 4–5');
    expect(pageLabel([4, 5, 6])).toBe('pp. 4–6');
    expect(pageLabel([4, 5, 7])).toBe('pp. 4–5, 7');
    expect(pageLabel([7, 4, 4, 5])).toBe('pp. 4–5, 7');
  });
});

describe('layoutBoxToViewport', () => {
  it('keeps a TOPLEFT box at its own top edge', () => {
    expect(
      layoutBoxToViewport(
        { l: 10, t: 20, r: 110, b: 40, coord_origin: 'TOPLEFT' },
        UNROTATED,
      ),
    ).toEqual({ left: 10, top: 20, width: 100, height: 20 });
  });

  it('converts a BOTTOMLEFT box from PDF space', () => {
    expect(
      layoutBoxToViewport(
        { l: 10, t: 772, r: 110, b: 752, coord_origin: 'BOTTOMLEFT' },
        UNROTATED,
      ),
    ).toEqual({ left: 10, top: 20, width: 100, height: 20 });
  });

  it('accepts t and b in either order for both origins', () => {
    expect(
      layoutBoxToViewport(
        { l: 10, t: 40, r: 110, b: 20, coord_origin: 'TOPLEFT' },
        UNROTATED,
      ),
    ).toEqual({ left: 10, top: 20, width: 100, height: 20 });
    expect(
      layoutBoxToViewport(
        { l: 10, t: 752, r: 110, b: 772, coord_origin: 'BOTTOMLEFT' },
        UNROTATED,
      ),
    ).toEqual({ left: 10, top: 20, width: 100, height: 20 });
  });

  it('scales every edge through the viewport transform', () => {
    expect(
      layoutBoxToViewport(
        { l: 10, t: 20, r: 110, b: 40, coord_origin: 'TOPLEFT' },
        SCALED_2,
      ),
    ).toEqual({ left: 20, top: 40, width: 200, height: 40 });
  });

  it('adds a non-zero view origin before transforming', () => {
    expect(
      layoutBoxToViewport(
        { l: 0, t: 0, r: 100, b: 20, coord_origin: 'TOPLEFT' },
        OFFSET_VIEW,
      ),
    ).toEqual({ left: 0, top: 0, width: 100, height: 20 });
    expect(
      layoutBoxToViewport(
        { l: 0, t: 792, r: 100, b: 772, coord_origin: 'BOTTOMLEFT' },
        OFFSET_VIEW,
      ),
    ).toEqual({ left: 0, top: 0, width: 100, height: 20 });
  });

  it('rotates a box with the page', () => {
    expect(
      layoutBoxToViewport(
        { l: 20, t: 30, r: 120, b: 50, coord_origin: 'TOPLEFT' },
        ROTATED_90,
      ),
    ).toEqual({ left: 742, top: 20, width: 20, height: 100 });
  });
});

describe('layoutBoxesForChunk', () => {
  const layout = [
    entry(0, 5, 1),
    entry(5, 10, 1),
    entry(10, 20, 2),
    entry(20, 25, 3),
  ];

  it('selects every overlapping entry and groups it by page', () => {
    expect(layoutBoxesForChunk(layout, 3, 12)).toEqual([
      { page: 1, boxes: [layout[0], layout[1]] },
      { page: 2, boxes: [layout[2]] },
    ]);
  });

  it('treats the entry range as half-open', () => {
    expect(layoutBoxesForChunk(layout, 5, 6)).toEqual([
      { page: 1, boxes: [layout[1]] },
    ]);
    expect(layoutBoxesForChunk(layout, 5, 5)).toEqual([]);
    expect(layoutBoxesForChunk(layout, 25, 30)).toEqual([]);
  });
});

describe('matchChunkInText', () => {
  it('matches across line breaks with character offsets', () => {
    const pages = [page(1, ['The quick', 'brown fox'])];
    expect(matchChunkInText('The quick\nbrown fox', pages)).toEqual([
      {
        page: 1,
        firstItem: 0,
        firstChar: 0,
        lastItem: 1,
        lastChar: 9,
      },
    ]);
  });

  it('matches a word hyphenated between two items without a space', () => {
    const pages = [page(1, ['infor-', 'mation flows'])];
    expect(matchChunkInText('information flows', pages)).toEqual([
      {
        page: 1,
        firstItem: 0,
        firstChar: 0,
        lastItem: 1,
        lastChar: 12,
      },
    ]);
  });

  it('matches a hyphenated line break inside one item', () => {
    const pages = [page(1, ['infor-\nmation flows'])];
    expect(matchChunkInText('information flows', pages)).toEqual([
      {
        page: 1,
        firstItem: 0,
        firstChar: 0,
        lastItem: 0,
        lastChar: 19,
      },
    ]);
  });

  it('matches a real compound across a line break', () => {
    const pages = [page(1, ['well-', 'known remedy'])];
    expect(matchChunkInText('well-known remedy', pages)).toEqual([
      {
        page: 1,
        firstItem: 0,
        firstChar: 0,
        lastItem: 1,
        lastChar: 12,
      },
    ]);
  });

  it('keeps a hyphen join across an empty text-layer item', () => {
    const pages = [page(1, ['infor-', '', 'mation flows'])];
    expect(matchChunkInText('information flows', pages)).toEqual([
      {
        page: 1,
        firstItem: 0,
        firstChar: 0,
        lastItem: 2,
        lastChar: 12,
      },
    ]);
  });

  it('keeps a hyphen join across a whitespace-only item', () => {
    const pages = [page(1, ['infor-', ' ', 'mation flows'])];
    expect(matchChunkInText('information flows', pages)).toEqual([
      {
        page: 1,
        firstItem: 0,
        firstChar: 0,
        lastItem: 2,
        lastChar: 12,
      },
    ]);
  });

  it('matches a decomposed accent against precomposed text', () => {
    const pages = [page(1, ['cafe\u0301'])];
    expect(matchChunkInText('café', pages)).toEqual([
      {
        page: 1,
        firstItem: 0,
        firstChar: 0,
        lastItem: 0,
        lastChar: 5,
      },
    ]);
  });

  it('matches a decomposed Vietnamese letter against precomposed text', () => {
    const pages = [page(1, ['Vie\u0323\u0302t'])];
    expect(matchChunkInText('Việt', pages)).toEqual([
      {
        page: 1,
        firstItem: 0,
        firstChar: 0,
        lastItem: 0,
        lastChar: 6,
      },
    ]);
  });

  it('normalizes NFKC while keeping source offsets', () => {
    const pages = [page(1, ['The \uFB01rst line'])];
    expect(matchChunkInText('The first line', pages)).toEqual([
      {
        page: 1,
        firstItem: 0,
        firstChar: 0,
        lastItem: 0,
        lastChar: 13,
      },
    ]);
  });

  it('drops Markdown syntax from the Chunk', () => {
    const pages = [page(1, ['The guide', 'See the site a b'])];
    expect(
      matchChunkInText(
        '## The **guide**\n\nSee [the site](https://example.com) | a | b |',
        pages,
      ),
    ).toEqual([
      {
        page: 1,
        firstItem: 0,
        firstChar: 0,
        lastItem: 1,
        lastChar: 16,
      },
    ]);
  });

  it('drops a Markdown table separator row', () => {
    const pages = [page(1, ['a b 1 2'])];
    expect(
      matchChunkInText('| a | b |\n| --- | --- |\n| 1 | 2 |', pages),
    ).toEqual([
      {
        page: 1,
        firstItem: 0,
        firstChar: 0,
        lastItem: 0,
        lastChar: 7,
      },
    ]);
  });

  it('matches a span across two pages', () => {
    const pages = [
      page(1, ['the end of page one']),
      page(2, ['the start of page two']),
    ];
    expect(
      matchChunkInText(
        'the end of page one the start of page two',
        pages,
      ),
    ).toEqual([
      {
        page: 1,
        firstItem: 0,
        firstChar: 0,
        lastItem: 0,
        lastChar: 19,
      },
      {
        page: 2,
        firstItem: 0,
        firstChar: 0,
        lastItem: 0,
        lastChar: 21,
      },
    ]);
  });

  it('finds an anchored match after many non-word first-word hits', () => {
    const filler = 'There Theory '.repeat(30);
    const pages = [
      page(1, [
        filler +
          'The report explains the calibration procedure in full detail',
      ]),
    ];
    const match = matchChunkInText(
      'The report explains the calibration procedure in detail',
      pages,
    );
    expect(match).not.toBeNull();
    expect(match?.[0]).toMatchObject({
      page: 1,
      firstItem: 0,
      firstChar: filler.length,
    });
  });

  it('matches when a few words are missing in the middle', () => {
    const text = 'alpha beta delta epsilon zeta eta theta iota kappa';
    const pages = [page(1, [text])];
    expect(
      matchChunkInText(
        'alpha beta gamma delta epsilon zeta eta theta iota kappa',
        pages,
      ),
    ).toEqual([
      {
        page: 1,
        firstItem: 0,
        firstChar: 0,
        lastItem: 0,
        lastChar: text.length,
      },
    ]);
  });

  it('rejects a short coincidental head whose tail is far away', () => {
    const pages = [
      page(1, [
        'The weather is fine. ' + 'filler '.repeat(100) + 'detail',
      ]),
    ];
    expect(
      matchChunkInText(
        'The report explains the calibration procedure in detail',
        pages,
      ),
    ).toBeNull();
  });

  it('returns null when too little matches', () => {
    const pages = [page(1, ['The weather is fine.'])];
    expect(
      matchChunkInText('A cited passage about taxes.', pages),
    ).toBeNull();
  });

  it('returns null for an empty Chunk', () => {
    expect(matchChunkInText('## **', [page(1, ['text'])])).toBeNull();
  });

  it('finds nothing in a large text quickly', () => {
    const pages: PageTextItems[] = [];
    for (let pageNumber = 1; pageNumber <= 300; pageNumber += 1) {
      pages.push(
        page(
          pageNumber,
          Array.from(
            { length: 2 },
            (_, index) =>
              `paragraph ${pageNumber} item ${index} the quick brown fox jumps over the lazy dog`,
          ),
        ),
      );
    }
    const started = performance.now();
    const found = matchChunkInText(
      'the missing sentence with several words that never appear together in the corpus',
      pages,
    );
    const elapsed = performance.now() - started;
    expect(found).toBeNull();
    expect(elapsed).toBeLessThan(200);
  });
});
