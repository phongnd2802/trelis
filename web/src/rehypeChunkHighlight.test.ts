import { describe, expect, it } from 'vitest';

import { rehypeChunkHighlight } from './rehypeChunkHighlight';

interface TestNode {
  type: string;
  value?: string;
  tagName?: string;
  children?: TestNode[];
  position?: {
    start?: { offset?: number };
    end?: { offset?: number };
  };
}

describe('rehypeChunkHighlight', () => {
  it('places a fenced code block text from its ancestor span and the source', () => {
    const source = '```go\nvalues[1]\n```';
    const tree: TestNode = {
      type: 'root',
      position: {
        start: { offset: 0 },
        end: { offset: source.length },
      },
      children: [
        {
          type: 'element',
          tagName: 'pre',
          position: {
            start: { offset: 0 },
            end: { offset: source.length },
          },
          children: [
            {
              type: 'element',
              tagName: 'code',
              position: {
                start: { offset: 0 },
                end: { offset: source.length },
              },
              children: [{ type: 'text', value: 'values[1]\n' }],
            },
          ],
        },
      ],
    };
    const start = source.indexOf('values');

    rehypeChunkHighlight({ start, end: start + 'values'.length })(tree, {
      toString: () => source,
    });

    const code = tree.children?.[0].children?.[0];
    expect(code?.children?.[0]).toMatchObject({
      type: 'element',
      tagName: 'mark',
      children: [{ type: 'text', value: 'values' }],
    });
    expect(code?.children?.[1]).toMatchObject({
      type: 'text',
      value: '[1]\n',
    });
  });
});