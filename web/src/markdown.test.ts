import { describe, expect, it } from 'vitest';

import { previewText } from './markdown';

describe('previewText', () => {
  it('strips the Markdown syntax a preview does not need', () => {
    expect(previewText('## Heading\n\nSome **bold** and a [link](https://example.com).')).toBe(
      'Heading Some bold and a link.',
    );
  });

  it('strips table dividers and closes the gap before punctuation', () => {
    expect(
      previewText(
        '| Region | Rate |\n| - | - |\n| North | 20% |\n\n**Note**: VAT.',
      ),
    ).toBe('Region Rate North 20% Note: VAT.');
  });

  it('truncates at the requested length with an ellipsis', () => {
    expect(previewText('one two three four five', 10)).toBe('one two th…');
  });

  it('keeps short text unchanged', () => {
    expect(previewText('Short text.')).toBe('Short text.');
  });
});
