import { CHUNK_HIGHLIGHT_CLASS, type Utf16Range } from './highlight';

interface HastPoint {
  offset?: number;
}

/** HastNode is the part of a hast node the highlight plugin reads and writes. */
interface HastNode {
  type: string;
  value?: string;
  tagName?: string;
  properties?: Record<string, unknown>;
  children?: HastNode[];
  position?: {
    start?: HastPoint;
    end?: HastPoint;
  };
}

interface SourceSpan {
  start: number;
  end: number;
}

function positionSpan(node: HastNode): SourceSpan | null {
  const start = node.position?.start?.offset;
  const end = node.position?.end?.offset;
  if (typeof start !== 'number' || typeof end !== 'number') return null;
  return { start, end };
}

// valueSpan returns where a text node's value sits in the Markdown source. A
// node whose value exactly fills its position uses that span; an
// offset-shifted one, such as an inline code span that carries its backticks,
// uses the value's only occurrence inside the span. A fenced code block's text
// node has no position, so it falls back to the nearest positioned ancestor's
// span. Null means the value cannot be placed, as with an escape or an entity
// whose rendered text is not a contiguous slice of the source.
function valueSpan(
  node: HastNode,
  source: string,
  inherited: SourceSpan | null,
): SourceSpan | null {
  const value = node.value ?? '';
  if (value.length === 0) return null;
  const span = positionSpan(node) ?? inherited;
  if (!span) return null;
  if (span.end - span.start === value.length) return span;

  const haystack = source.slice(span.start, span.end);
  const index = haystack.indexOf(value);
  if (index < 0 || haystack.indexOf(value, index + 1) >= 0) return null;
  return {
    start: span.start + index,
    end: span.start + index + value.length,
  };
}

function markNode(children: HastNode[]): HastNode {
  return {
    type: 'element',
    tagName: 'mark',
    properties: {
      className: [CHUNK_HIGHLIGHT_CLASS],
      'data-chunk-highlight': true,
    },
    children,
  };
}

// highlightTextNode returns node split around range, one mark replacing the
// whole node, or null when the range misses it. A positioned node whose value
// cannot be placed in its source span is marked whole when the range touches
// it: escapes and entities render text that is not a slice of the source.
function highlightTextNode(
  node: HastNode,
  range: Utf16Range,
  source: string,
  inherited: SourceSpan | null,
): HastNode[] | null {
  const positioned = positionSpan(node) !== null;
  const span = valueSpan(node, source, inherited);
  if (!span) {
    if (!positioned) return null;
    const own = positionSpan(node);
    if (!own || own.end <= range.start || own.start >= range.end) return null;
    return [markNode([node])];
  }

  if (span.end <= range.start || span.start >= range.end) return null;
  if (span.start >= range.start && span.end <= range.end) {
    return [markNode([node])];
  }

  const value = node.value ?? '';
  const localStart = Math.max(range.start, span.start) - span.start;
  const localEnd = Math.min(range.end, span.end) - span.start;
  const pieces: HastNode[] = [];
  if (localStart > 0) {
    pieces.push({ type: 'text', value: value.slice(0, localStart) });
  }
  pieces.push(
    markNode([{ type: 'text', value: value.slice(localStart, localEnd) }]),
  );
  if (localEnd < value.length) {
    pieces.push({ type: 'text', value: value.slice(localEnd) });
  }
  return pieces;
}

function highlightChildren(
  node: HastNode,
  range: Utf16Range,
  source: string,
  inherited: SourceSpan | null,
): void {
  if (!node.children) return;

  const span = positionSpan(node) ?? inherited;
  // Only a code block's text lacks a position, so only there does the
  // ancestor's span stand in; the whitespace text between other blocks stays
  // unmarked.
  const childSpan =
    node.tagName === 'pre' || node.tagName === 'code' ? span : null;
  const children: HastNode[] = [];
  for (const child of node.children) {
    if (child.type === 'text') {
      const replacement = highlightTextNode(child, range, source, childSpan);
      if (replacement) {
        children.push(...replacement);
        continue;
      }
    }
    children.push(child);
  }
  node.children = children;

  for (const child of children) {
    if (child.type === 'element' && child.tagName !== 'mark') {
      highlightChildren(child, range, source, childSpan);
    }
  }
}

/**
 * rehypeChunkHighlight is a rehype plugin that wraps the text of range in
 * mark elements, splitting a text node that straddles it. It reads the
 * Markdown source from the vfile to place a fenced code block's text, whose
 * node carries no position of its own.
 */
export function rehypeChunkHighlight(options: Utf16Range) {
  return (tree: HastNode, file: { toString(): string }): void => {
    if (options.start >= options.end) return;
    highlightChildren(tree, options, String(file), null);
  };
}