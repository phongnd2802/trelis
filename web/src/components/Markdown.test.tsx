import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { Markdown } from './Markdown';
import type { SourceCache } from '../sources';
import type { Citation } from '../types';

const documentInfo = {
  id: 'doc-1',
  title: 'Tax Guide',
  file_name: 'tax.md',
  file_type: 'md',
  file_size: 10,
  parse_status: 'completed' as const,
  owned: true,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
};

const chunk = {
  id: 'chunk-1',
  document_id: 'doc-1',
  seq: 3,
  content: 'The chunk text.',
  context_header: '',
  start_offset: 0,
  end_offset: 15,
};

const sources: SourceCache = {
  document: () => Promise.resolve(documentInfo),
  chunk: () => Promise.resolve(chunk),
};

const citations: Citation[] = [1, 2, 3, 4, 5, 6, 7, 8].map((marker) => ({
  marker,
  chunk_id: `chunk-${marker}`,
  document_id: `doc-${marker}`,
}));

function renderMarkdown(markdown: string, known: Citation[] = []) {
  const onOpenSource = vi.fn();
  const result = render(
    <Markdown
      citations={known}
      sources={sources}
      onOpenSource={onOpenSource}
    >
      {markdown}
    </Markdown>,
  );
  return { ...result, onOpenSource };
}

function renderCursor(markdown: string) {
  return render(
    <Markdown sources={sources} cursor>
      {markdown}
    </Markdown>,
  );
}

function cursorIn(container: HTMLElement): HTMLElement {
  const cursors = container.querySelectorAll<HTMLElement>(
    '[data-streaming-cursor]',
  );
  expect(cursors).toHaveLength(1);
  return cursors[0];
}

describe('Markdown', () => {
  it('renders GitHub-flavoured Markdown and opens links in a new tab', () => {
    const { container } = renderMarkdown(
      [
        '## Heading',
        '',
        '- one',
        '- two',
        '',
        '| a | b |',
        '| - | - |',
        '| 1 | 2 |',
        '',
        '[link](https://example.com)',
      ].join('\n'),
    );

    expect(screen.getByRole('heading', { name: 'Heading' })).toBeInTheDocument();
    expect(screen.getAllByRole('listitem')).toHaveLength(2);
    expect(screen.getByRole('table')).toBeInTheDocument();
    expect(screen.getByRole('cell', { name: '1' })).toBeInTheDocument();

    const link = screen.getByRole('link', { name: 'link' });
    expect(link).toHaveAttribute('href', 'https://example.com');
    expect(link).toHaveAttribute('target', '_blank');
    expect(link).toHaveAttribute('rel', 'noopener noreferrer');

    expect(container.querySelector('table')?.parentElement).toHaveClass('overflow-x-auto');
    expect(screen.getByRole('table')).toHaveClass('min-w-[36rem]');
  });

  it('shows raw HTML as text and creates no element for it', () => {
    const { container } = renderMarkdown(
      'Before <script>alert("x")</script> after\n\n<img src=x onerror="alert(1)">',
    );

    expect(container.querySelector('script')).toBeNull();
    expect(container.querySelector('img')).toBeNull();
    expect(container.textContent).toContain('<script>alert("x")</script>');
    expect(container.textContent).toContain('<img src=x onerror="alert(1)">');
  });

  it('shows raw HTML inside a list item and a table cell as text', () => {
    const { container } = renderMarkdown(
      ['- <b>bold</b> item', '', '| source |', '| - |', '| <i>cell</i> |'].join('\n'),
    );

    expect(container.querySelector('b')).toBeNull();
    expect(container.querySelector('i')).toBeNull();
    expect(container.textContent).toContain('<b>bold</b> item');
    expect(container.textContent).toContain('<i>cell</i>');
  });

  it('renders a citation chip for each cited marker and leaves the rest as text', () => {
    renderMarkdown(
      [
        'See [1], [2, 3], [4](https://example.com), `[5]`, **[6]** and [8].',
        '',
        '| Source |',
        '| - |',
        '| [7] |',
      ].join('\n'),
      citations,
    );

    for (const marker of [1, 2, 3, 6, 7, 8]) {
      expect(screen.getByRole('button', { name: `Source ${marker}` })).toBeInTheDocument();
    }
    expect(screen.queryByRole('button', { name: 'Source 4' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Source 5' })).not.toBeInTheDocument();

    const link = screen.getByRole('link', { name: '4' });
    expect(link).toHaveAttribute('target', '_blank');
    expect(screen.getByText('[5]')).toBeInTheDocument();
  });

  it('turns a cited marker used as a reference into a chip', () => {
    renderMarkdown('[1]: https://example.com/one\n\nSee [1] and [2].', citations);

    expect(screen.getByRole('button', { name: 'Source 1' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Source 2' })).toBeInTheDocument();
  });

  it('turns a cited marker list used as a reference into chips', () => {
    renderMarkdown('[1, 3]: https://example.com/list\n\nSee [1, 3].', citations);

    expect(screen.getByRole('button', { name: 'Source 1' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Source 3' })).toBeInTheDocument();
  });

  it('reports the clicked chip with its source', async () => {
    const user = userEvent.setup();
    const { onOpenSource } = renderMarkdown('See [1].', citations);

    await user.click(screen.getByRole('button', { name: 'Source 1' }));

    expect(onOpenSource).toHaveBeenCalledWith(
      { marker: 1, chunkId: 'chunk-1', documentId: 'doc-1' },
      expect.any(HTMLButtonElement),
    );
  });

  it('keeps an unclosed fence as code while the answer streams', () => {
    renderMarkdown('```go\nvalues[1]\n\nstill [2]', citations);

    expect(screen.queryByRole('button', { name: 'Source 1' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Source 2' })).not.toBeInTheDocument();
    expect(screen.getByText(/values\[1\]/)).toBeInTheDocument();
  });
});

describe('Markdown streaming cursor', () => {
  it('puts the cursor at the end of the last paragraph', () => {
    const { container } = renderCursor('First paragraph.\n\nLast paragraph.');

    const cursor = cursorIn(container);
    expect(cursor.closest('p')).toHaveTextContent('Last paragraph.');
  });

  it('puts the cursor at the end of the last item of a nested list', () => {
    const { container } = renderCursor('- one\n  - two\n  - three');

    const cursor = cursorIn(container);
    expect(cursor.closest('li')).toHaveTextContent('three');
    expect(cursor.closest('ul')?.parentElement?.tagName).toBe('LI');
  });

  it('puts the cursor at the end of the last table cell', () => {
    const { container } = renderCursor('| a | b |\n| - | - |\n| 1 | 2 |');

    const cursor = cursorIn(container);
    expect(cursor.closest('td')).toHaveTextContent('2');
  });

  it('puts the cursor inside a blockquote', () => {
    const { container } = renderCursor('> quoted text');

    const cursor = cursorIn(container);
    expect(cursor.closest('blockquote')).toHaveTextContent('quoted text');
  });

  it('puts the cursor after a trailing code block', () => {
    const { container } = renderCursor('Before.\n\n```\ncode\n```');

    const cursor = cursorIn(container);
    expect(cursor.previousElementSibling?.tagName).toBe('PRE');
  });

  it('puts the cursor after a trailing rule', () => {
    const { container } = renderCursor('Before.\n\n---');

    const cursor = cursorIn(container);
    expect(cursor.previousElementSibling?.tagName).toBe('HR');
  });

  it('renders no cursor when the cursor prop is off', () => {
    const { container } = renderMarkdown('Plain answer.');

    expect(
      container.querySelectorAll('[data-streaming-cursor]'),
    ).toHaveLength(0);
  });
});

function renderHighlighted(
  markdown: string,
  highlight: { start: number; end: number },
) {
  return render(
    <Markdown images={false} highlight={highlight}>
      {markdown}
    </Markdown>,
  );
}

function markTexts(container: HTMLElement): (string | null)[] {
  return Array.from(container.querySelectorAll('mark')).map(
    (mark) => mark.textContent,
  );
}

describe('Markdown highlight', () => {
  it('marks text inside one paragraph and leaves the rest intact', () => {
    const markdown = 'The quick brown fox jumps.';
    const start = markdown.indexOf('quick');
    const { container } = renderHighlighted(markdown, {
      start,
      end: start + 'quick'.length,
    });

    const marks = container.querySelectorAll('mark');
    expect(marks).toHaveLength(1);
    expect(marks[0]).toHaveTextContent('quick');
    expect(marks[0]).toHaveAttribute('data-chunk-highlight');
    expect(marks[0]).toHaveClass('bg-yellow-200/70', 'dark:bg-yellow-500/30');
    expect(marks[0].closest('p')).toHaveTextContent(markdown);
  });

  it('marks a range across bold text and a link', () => {
    const markdown =
      'See **bold words** and [a link](https://example.com) now.';
    const start = markdown.indexOf('bold');
    const end = markdown.indexOf('a link') + 'a link'.length;
    const { container } = renderHighlighted(markdown, { start, end });

    expect(markTexts(container)).toEqual(['bold words', ' and ', 'a link']);
    expect(container.querySelector('strong mark')).toHaveTextContent(
      'bold words',
    );
    expect(container.querySelector('a mark')).toHaveTextContent('a link');
  });

  it('marks a range across two paragraphs and a list', () => {
    const markdown =
      'First **bold** here.\n\n- item one\n- item two\n\nLast line.';
    const start = markdown.indexOf('bold');
    const end = markdown.indexOf('item two') + 'item two'.length;
    const { container } = renderHighlighted(markdown, { start, end });

    expect(markTexts(container)).toEqual([
      'bold',
      ' here.',
      'item one',
      'item two',
    ]);
    expect(screen.getByText('item one').closest('li')).toHaveTextContent(
      'item one',
    );
    expect(screen.getByText('item two').closest('li')).toHaveTextContent(
      'item two',
    );
  });

  it('marks the whole text node when its source and value do not line up', () => {
    const markdown = 'one \\*two\\* three';
    const start = markdown.indexOf('two');
    const { container } = renderHighlighted(markdown, {
      start,
      end: start + 'two'.length,
    });

    expect(markTexts(container)).toEqual(['one *two* three']);
  });

  it('marks a range inside a fenced code block', () => {
    const markdown = 'Before.\n\n```go\nvalues[1] = 2\n```\n\nAfter.';
    const start = markdown.indexOf('values');
    const { container } = renderHighlighted(markdown, {
      start,
      end: start + 'values'.length,
    });

    expect(markTexts(container)).toEqual(['values']);
    expect(container.querySelector('pre mark')).toHaveTextContent('values');
  });

  it('marks a range from a paragraph into a fenced code block', () => {
    const markdown = 'Before code.\n\n```\ninside code\n```';
    const start = markdown.indexOf('code.');
    const end = markdown.indexOf('inside') + 'inside'.length;
    const { container } = renderHighlighted(markdown, { start, end });

    expect(markTexts(container)).toEqual(['code.', 'inside']);
    expect(container.querySelector('pre mark')).toHaveTextContent('inside');
  });

  it('marks up to the end of a range inside an inline code span', () => {
    const markdown = 'See `values[1]` now.';
    const start = markdown.indexOf('See');
    const end = markdown.indexOf('[1]');
    const { container } = renderHighlighted(markdown, { start, end });

    expect(markTexts(container)).toEqual(['See ', 'values']);
    expect(container.querySelector('code mark')).toHaveTextContent('values');
  });

  it('renders no mark without a highlight', () => {
    const { container } = render(
      <Markdown images={false}>The quick brown fox.</Markdown>,
    );

    expect(container.querySelectorAll('mark')).toHaveLength(0);
  });

  it('renders no mark for an empty range', () => {
    const { container } = renderHighlighted('The quick brown fox.', {
      start: 4,
      end: 4,
    });

    expect(container.querySelectorAll('mark')).toHaveLength(0);
  });
});

describe('Markdown images', () => {
  it('shows an image by default', () => {
    render(
      <Markdown sources={sources}>
        {'![Chart](https://example.com/chart.png)'}
      </Markdown>,
    );

    expect(screen.getByRole('img', { name: 'Chart' })).toHaveAttribute(
      'src',
      'https://example.com/chart.png',
    );
  });

  it('shows an image as its alt text when images are off', () => {
    render(
      <Markdown images={false}>
        {'![Tracking pixel](https://example.com/pixel.png)'}
      </Markdown>,
    );

    expect(screen.getByText('[image: Tracking pixel]')).toBeInTheDocument();
    expect(screen.queryByRole('img')).not.toBeInTheDocument();
  });
});
