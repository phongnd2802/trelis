import { describe, expect, it } from 'vitest';

import { markerSegments } from './answer';

const citations = [
  { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' },
  { marker: 2, chunk_id: 'chunk-2', document_id: 'doc-2' },
];

const citationsWithThree = [
  ...citations,
  { marker: 3, chunk_id: 'chunk-3', document_id: 'doc-3' },
];

describe('markerSegments', () => {
  it('turns cited markers into citations and leaves an uncited marker as text', () => {
    expect(markerSegments('Sources [1] and [2], not [3].', citations)).toEqual([
      { type: 'text', text: 'Sources ' },
      {
        type: 'citation',
        marker: 1,
        chunkId: 'chunk-1',
        documentId: 'doc-1',
        text: '[1]',
      },
      { type: 'text', text: ' and ' },
      {
        type: 'citation',
        marker: 2,
        chunkId: 'chunk-2',
        documentId: 'doc-2',
        text: '[2]',
      },
      { type: 'text', text: ', not [3].' },
    ]);
  });

  it('keeps text without citations as one segment', () => {
    expect(markerSegments('No sources here.', citations)).toEqual([
      { type: 'text', text: 'No sources here.' },
    ]);
  });

  it('renders a cited marker list as text brackets and one citation per source', () => {
    expect(markerSegments('Both [1, 3] and [2,3].', citationsWithThree)).toEqual([
      { type: 'text', text: 'Both [' },
      {
        type: 'citation',
        marker: 1,
        chunkId: 'chunk-1',
        documentId: 'doc-1',
        text: '1',
      },
      { type: 'text', text: ', ' },
      {
        type: 'citation',
        marker: 3,
        chunkId: 'chunk-3',
        documentId: 'doc-3',
        text: '3',
      },
      { type: 'text', text: '] and [' },
      {
        type: 'citation',
        marker: 2,
        chunkId: 'chunk-2',
        documentId: 'doc-2',
        text: '2',
      },
      { type: 'text', text: ',' },
      {
        type: 'citation',
        marker: 3,
        chunkId: 'chunk-3',
        documentId: 'doc-3',
        text: '3',
      },
      { type: 'text', text: '].' },
    ]);
  });

  it('leaves an uncited number in a list as text', () => {
    expect(markerSegments('Mixed [1, 9].', citations)).toEqual([
      { type: 'text', text: 'Mixed [' },
      {
        type: 'citation',
        marker: 1,
        chunkId: 'chunk-1',
        documentId: 'doc-1',
        text: '1',
      },
      { type: 'text', text: ', 9].' },
    ]);
  });

  it('leaves a whole list as text when none of its numbers is cited', () => {
    expect(markerSegments('Nowhere [7, 9].', citations)).toEqual([
      { type: 'text', text: 'Nowhere [7, 9].' },
    ]);
  });

  it('does not cite a marker or list used as a Markdown link', () => {
    const text = 'See [2](https://example.com/thue), [1, 3](https://example.com/x), and [1].';

    expect(markerSegments(text, citationsWithThree)).toEqual([
      {
        type: 'text',
        text: 'See [2](https://example.com/thue), [1, 3](https://example.com/x), and ',
      },
      {
        type: 'citation',
        marker: 1,
        chunkId: 'chunk-1',
        documentId: 'doc-1',
        text: '[1]',
      },
      { type: 'text', text: '.' },
    ]);
  });

  it('leaves a marker at the end of the run as text when an opening parenthesis follows', () => {
    expect(markerSegments('See [1]', citations, true)).toEqual([
      { type: 'text', text: 'See [1]' },
    ]);
  });
});
