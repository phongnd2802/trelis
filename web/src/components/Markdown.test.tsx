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
};

const chunk = {
  id: 'chunk-1',
  document_id: 'doc-1',
  seq: 3,
  content: 'The chunk text.',
  context_header: '',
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
