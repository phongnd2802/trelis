import { describe, expect, it } from 'vitest';

import { displayChunkText, figuresInChunk } from './figures';

const figureID = '3b0c6b3e-6a4b-5a4c-8c51-0f2a4f0b2c11';
const otherID = '9a8d7c6b-5e4f-4a3b-8c2d-1e0f9a8b7c6d';

describe('figuresInChunk', () => {
  it('returns each kept Figure once, in the order it is cited', () => {
    const content = [
      'Intro',
      `![Shipping chart](figure:${figureID})`,
      'Middle',
      `![](figure:${otherID})`,
      `Again ![Shipping chart](figure:${figureID})`,
    ].join('\n');

    expect(figuresInChunk(content)).toEqual([
      { id: figureID, alt: 'Shipping chart' },
      { id: otherID, alt: '' },
    ]);
  });

  it('ignores a skipped image and ordinary links', () => {
    const content = `![logo]() and [docs](https://example.com/x.png) and ![](figure:${figureID})`;

    expect(figuresInChunk(content)).toEqual([{ id: figureID, alt: '' }]);
  });

  it('returns nothing for a Chunk without Figures', () => {
    expect(figuresInChunk('Plain words only.')).toEqual([]);
  });
});

describe('displayChunkText', () => {
  it('shows a kept Figure as its alt text', () => {
    const content = `Before ![Shipping chart](figure:${figureID}) after.`;

    expect(displayChunkText(content)).toBe('Before [Figure: Shipping chart] after.');
  });

  it('shows a kept Figure with no alt as Figure', () => {
    expect(displayChunkText(`![](figure:${figureID})`)).toBe('[Figure]');
  });

  it('shows a skipped image as its alt text and drops one with none', () => {
    expect(displayChunkText('![tiny logo]() and ![ ]() and ![]()')).toBe(
      '[Image: tiny logo] and [Image:  ] and ',
    );
  });

  it('leaves ordinary Markdown alone', () => {
    const content = 'See [the guide](https://example.com) and ![a diagram](https://example.com/a.png).';

    expect(displayChunkText(content)).toBe(content);
  });
});
