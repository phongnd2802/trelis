import type {
  Definition,
  Emphasis,
  Link,
  LinkReference,
  Paragraph,
  PhrasingContent,
  Root,
  Text,
} from 'mdast';
import { describe, expect, it } from 'vitest';

import { citationSelection, citationSiblings, citationSource, remarkCitations } from './citations';
import type { Citation } from './types';

const citations: Citation[] = [
  { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-1' },
  { marker: 2, chunk_id: 'chunk-2', document_id: 'doc-2' },
  { marker: 3, chunk_id: 'chunk-3', document_id: 'doc-3' },
];

function text(value: string): Text {
  return { type: 'text', value };
}

function cite(marker: number, label: string): Text {
  return {
    type: 'text',
    value: label,
    data: {
      hName: 'cite',
      hProperties: {
        'data-marker': String(marker),
        'data-chunk-id': `chunk-${marker}`,
        'data-document-id': `doc-${marker}`,
      },
    },
  };
}

function paragraph(...children: PhrasingContent[]): Paragraph {
  return { type: 'paragraph', children };
}

function root(...children: Root['children']): Root {
  return { type: 'root', children };
}

function definition(identifier: string): Definition {
  return {
    type: 'definition',
    identifier,
    label: identifier,
    url: `https://example.com/${identifier}`,
  };
}

function linkReference(identifier: string): LinkReference {
  return {
    type: 'linkReference',
    identifier,
    label: identifier,
    referenceType: 'shortcut',
    children: [text(identifier)],
  };
}

function childrenOf(tree: Root, index = 0): PhrasingContent[] {
  return (tree.children[index] as Paragraph).children;
}

function run(tree: Root, known: Citation[] = citations): Root {
  remarkCitations(known)(tree);
  return tree;
}

describe('remarkCitations', () => {
  it('turns a cited marker into a citation node and leaves an uncited marker as text', () => {
    expect(childrenOf(run(root(paragraph(text('See [1] and [9].')))))).toEqual([
      text('See '),
      cite(1, '[1]'),
      text(' and [9].'),
    ]);
  });

  it('keeps a list as text brackets and one citation node per cited number', () => {
    expect(childrenOf(run(root(paragraph(text('Both [1, 9] and [2,3].')))))).toEqual([
      text('Both ['),
      cite(1, '1'),
      text(', 9] and ['),
      cite(2, '2'),
      text(','),
      cite(3, '3'),
      text('].'),
    ]);
  });

  it('leaves a wholly uncited list as one text node', () => {
    expect(childrenOf(run(root(paragraph(text('Nowhere [7, 9].')))))).toEqual([
      text('Nowhere [7, 9].'),
    ]);
  });

  it('leaves a marker inside inline code as text', () => {
    expect(
      childrenOf(
        run(
          root(
            paragraph(
              text('Use '),
              { type: 'inlineCode', value: '[1]' },
              text(' then [2].'),
            ),
          ),
        ),
      ),
    ).toEqual([
      text('Use '),
      { type: 'inlineCode', value: '[1]' },
      text(' then '),
      cite(2, '[2]'),
      text('.'),
    ]);
  });

  it('leaves a marker inside indented code, a tilde fence or a fenced block in a blockquote as text', () => {
    const tree = run(
      root(
        { type: 'code', value: 'indented [1]' },
        { type: 'code', lang: 'go', value: 'tilde [1]' },
        {
          type: 'blockquote',
          children: [{ type: 'code', value: 'quoted [1]' }],
        },
        paragraph(text('Done [2].')),
      ),
    );

    expect(tree.children.slice(0, 3)).toEqual([
      { type: 'code', value: 'indented [1]' },
      { type: 'code', lang: 'go', value: 'tilde [1]' },
      {
        type: 'blockquote',
        children: [{ type: 'code', value: 'quoted [1]' }],
      },
    ]);
    expect(childrenOf(tree, 3)).toEqual([
      text('Done '),
      cite(2, '[2]'),
      text('.'),
    ]);
  });

  it('leaves a marker followed by an opening parenthesis as text', () => {
    expect(childrenOf(run(root(paragraph(text('See [1](note) and [2].')))))).toEqual([
      text('See [1](note) and '),
      cite(2, '[2]'),
      text('.'),
    ]);
  });

  it('leaves a marker as text when the next sibling text starts with a parenthesis', () => {
    expect(
      childrenOf(run(root(paragraph(text('See [1]'), text('(note) and [2].'))))),
    ).toEqual([
      text('See [1]'),
      text('(note) and '),
      cite(2, '[2]'),
      text('.'),
    ]);
  });

  it('cites a marker inside emphasis', () => {
    const emphasis: Emphasis = { type: 'emphasis', children: [text('[1]')] };

    expect(childrenOf(run(root(paragraph(emphasis, text(' says so.')))))).toEqual([
      { type: 'emphasis', children: [cite(1, '[1]')] },
      text(' says so.'),
    ]);
  });

  it('cites a marker whose escaped brackets Markdown renders as a marker', () => {
    // The source is \[1\]; the server sees the escapes and leaves it text,
    // while the client follows the marker Markdown renders.
    expect(childrenOf(run(root(paragraph(text('See [1].')))))).toEqual([
      text('See '),
      cite(1, '[1]'),
      text('.'),
    ]);
  });

  it('keeps a marker followed by an escaped parenthesis as text', () => {
    // The source is [1]\(note); the client follows the rendered parenthesis,
    // while the server sees the backslash and cites the marker.
    expect(childrenOf(run(root(paragraph(text('See [1](note).')))))).toEqual([
      text('See [1](note).'),
    ]);
  });

  it('cites a marker after a backslash-escaped backtick', () => {
    // The source is \` [1] `; Markdown renders the first backtick literally,
    // while the server pairs the two backticks and reads [1] as code.
    expect(childrenOf(run(root(paragraph(text('` [1] `')))))).toEqual([
      text('` '),
      cite(1, '[1]'),
      text(' `'),
    ]);
  });

  it('leaves a marker inside a link label as text, though the server would cite it', () => {
    const link: Link = {
      type: 'link',
      url: 'https://example.com',
      children: [text('see [1]')],
    };

    expect(childrenOf(run(root(paragraph(link, text(' and [2].')))))).toEqual([
      link,
      text(' and '),
      cite(2, '[2]'),
      text('.'),
    ]);
  });

  it('turns a reference whose label is a cited marker into a chip', () => {
    const source = definition('1');
    const tree = run(
      root(source, paragraph(linkReference('1'), text(' and [2].'))),
    );

    expect(tree.children[0]).toEqual(source);
    expect(childrenOf(tree, 1)).toEqual([
      cite(1, '[1]'),
      text(' and '),
      cite(2, '[2]'),
      text('.'),
    ]);
  });

  it('turns a reference whose label is a cited marker list into text and chips', () => {
    const source = definition('1, 3');
    const tree = run(root(source, paragraph(linkReference('1, 3'), text('.'))));

    expect(tree.children[0]).toEqual(source);
    expect(childrenOf(tree, 1)).toEqual([
      text('['),
      cite(1, '1'),
      text(', '),
      cite(3, '3'),
      text(']'),
      text('.'),
    ]);
  });

  it('leaves a reference whose label is not cited as a link', () => {
    const reference = linkReference('9');
    const tree = run(root(definition('9'), paragraph(reference, text('.'))));

    expect(childrenOf(tree, 1)).toEqual([reference, text('.')]);
  });
});

describe('citationSiblings', () => {
  const answerCitations: Citation[] = [
    { marker: 3, chunk_id: 'chunk-3', document_id: 'doc-1' },
    { marker: 1, chunk_id: 'chunk-1', document_id: 'doc-2' },
    { marker: 2, chunk_id: 'chunk-2', document_id: 'doc-1' },
    { marker: 2, chunk_id: 'chunk-2', document_id: 'doc-1' },
    { marker: 4, chunk_id: 'chunk-4', document_id: 'doc-1' },
  ];

  it('keeps the same Document’s citations once each in marker order, with the source itself', () => {
    const source = citationSource(answerCitations[0]);

    expect(citationSiblings(source, answerCitations)).toEqual([
      { marker: 2, chunkId: 'chunk-2', documentId: 'doc-1' },
      { marker: 3, chunkId: 'chunk-3', documentId: 'doc-1' },
      { marker: 4, chunkId: 'chunk-4', documentId: 'doc-1' },
    ]);
  });

  it('includes a source the answer cites nowhere else on its own', () => {
    const source = { ...citationSource(answerCitations[1]), documentId: 'doc-9' };

    expect(citationSiblings(source, answerCitations)).toEqual([
      { marker: 1, chunkId: 'chunk-1', documentId: 'doc-9' },
    ]);
  });

  it('fills the siblings onto the selected source', () => {
    const source = citationSource(answerCitations[0]);

    expect(citationSelection(source, answerCitations)).toEqual({
      ...source,
      siblings: citationSiblings(source, answerCitations),
    });
  });
});
