import { useMemo, type ReactNode } from 'react';
import type { Parent, Root, Text } from 'mdast';
import ReactMarkdown, { type Components, type Options } from 'react-markdown';
import remarkGfm from 'remark-gfm';

import { CITATION_ATTRIBUTES, remarkCitations } from '../citations';
import { cn } from '@/lib/utils';
import type { SourceCache } from '../sources';
import type { Citation, OpenSource, SelectedSource } from '../types';
import { CitationChip } from './CitationChip';

interface MarkdownProps {
  children: string;
  citations?: Citation[];
  /** sources loads cited Chunks and Documents; required with citations. */
  sources?: SourceCache;
  onOpenSource?: OpenSource;
  cursor?: boolean;
  hoverPreview?: boolean;
  /** images shows a Markdown image; when false its alt text is shown instead. */
  images?: boolean;
  className?: string;
}

const TEXT_BLOCKS = new Set(['paragraph', 'heading', 'tableCell']);
const BLOCK_CONTAINERS = new Set([
  'blockquote',
  'list',
  'listItem',
  'table',
  'tableRow',
  'tableCell',
  'paragraph',
  'heading',
]);
const VISIBLE_LEAVES = new Set(['code', 'thematicBreak', 'html']);

function cursorNode(): Text {
  return {
    type: 'text',
    value: '\u200B',
    data: {
      hName: 'span',
      hProperties: {
        className: ['streaming-cursor'],
        'data-streaming-cursor': 'true',
        'aria-hidden': 'true',
      },
    },
  };
}

// lastTextBlock is where the streaming cursor belongs: at the end of the last
// paragraph, heading or table cell, or after the content when that end is a
// code block or rule.
function lastTextBlock(root: Root): Parent | null {
  for (let index = root.children.length - 1; index >= 0; index -= 1) {
    const child = root.children[index];
    if (!('children' in child)) {
      if (VISIBLE_LEAVES.has(child.type)) return null;
      continue;
    }

    let block: Parent | null = null;
    let parent: Parent = child as Parent;
    for (;;) {
      if (TEXT_BLOCKS.has(parent.type)) block = parent;
      const last = parent.children[parent.children.length - 1];
      if (!last || !BLOCK_CONTAINERS.has(last.type)) return block;
      parent = last as Parent;
    }
  }
  return null;
}

function remarkStreamingCursor() {
  return (tree: Root): void => {
    const block = lastTextBlock(tree) ?? tree;
    block.children.push(cursorNode());
  };
}

interface CitationElementProps {
  children?: ReactNode;
  [CITATION_ATTRIBUTES.marker]?: string;
  [CITATION_ATTRIBUTES.chunkId]?: string;
  [CITATION_ATTRIBUTES.documentId]?: string;
}

/**
 * Markdown renders GitHub-flavoured Markdown for an answer or a Chunk. Raw
 * HTML stays text, every link opens in a new tab, and cited markers become
 * source chips when citations are given.
 */
export function Markdown({
  children,
  citations,
  sources,
  onOpenSource,
  cursor = false,
  hoverPreview = true,
  images = true,
  className,
}: MarkdownProps) {
  const components = useMemo<Components>(() => {
    const configured: Components = {
      a: ({ href, title, children: linkChildren }) => (
        <a
          href={href}
          title={title}
          target="_blank"
          rel="noopener noreferrer"
        >
          {linkChildren}
        </a>
      ),
      table: ({ children: tableChildren }) => (
        <div className="overflow-x-auto">
          <table className="min-w-[36rem]">{tableChildren}</table>
        </div>
      ),
    };

    if (!images) {
      configured.img = ({ alt }) => (
        <span className="text-muted-foreground">[image: {alt ?? ''}]</span>
      );
    }

    if (sources) {
      const sourceCache = sources;
      configured.cite = (props) => {
        const attributes = props as unknown as CitationElementProps;
        const source: SelectedSource = {
          marker: Number(attributes[CITATION_ATTRIBUTES.marker]),
          chunkId: attributes[CITATION_ATTRIBUTES.chunkId] ?? '',
          documentId: attributes[CITATION_ATTRIBUTES.documentId] ?? '',
        };
        return (
          <CitationChip
            source={source}
            label={typeof attributes.children === 'string' ? attributes.children : ''}
            sources={sourceCache}
            onOpenSource={onOpenSource}
            hoverPreview={hoverPreview}
          />
        );
      };
    }

    return configured;
  }, [hoverPreview, images, onOpenSource, sources]);

  const remarkPlugins = useMemo<NonNullable<Options['remarkPlugins']>>(() => {
    const plugins: NonNullable<Options['remarkPlugins']> = [remarkGfm];
    if (citations && citations.length > 0) {
      plugins.push([remarkCitations, citations]);
    }
    if (cursor) plugins.push(remarkStreamingCursor);
    return plugins;
  }, [citations, cursor]);

  return (
    <div
      className={cn(
        'prose prose-sm dark:prose-invert max-w-none break-words',
        'prose-headings:text-foreground prose-p:text-foreground prose-li:text-foreground',
        'prose-strong:text-foreground prose-code:text-foreground prose-a:text-foreground',
        'prose-th:text-foreground prose-td:text-foreground',
        className,
      )}
    >
      <ReactMarkdown remarkPlugins={remarkPlugins} components={components}>
        {children}
      </ReactMarkdown>
    </div>
  );
}
