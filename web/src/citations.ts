import type { LinkReference, Parent, Root, Text } from 'mdast';

import { markerSegments } from './answer';
import type { Citation, SelectedSource, SourceRef } from './types';

/** CITATION_ATTRIBUTES names the cite element's data attributes, shared by the plugin and Markdown. */
export const CITATION_ATTRIBUTES = {
  marker: 'data-marker',
  chunkId: 'data-chunk-id',
  documentId: 'data-document-id',
} as const;

/** citationSource builds the source panel's view of a citation. */
export function citationSource(citation: Citation): SourceRef {
  return {
    marker: citation.marker,
    chunkId: citation.chunk_id,
    documentId: citation.document_id,
  };
}

/**
 * citationSiblings returns the sources of source's Document that citations
 * cite, unique by marker and in marker order, with source itself included.
 */
export function citationSiblings(
  source: SourceRef,
  citations: Citation[],
): SourceRef[] {
  const seen = new Set<number>();
  const sameDocument = [
    ...citations,
    {
      marker: source.marker,
      chunk_id: source.chunkId,
      document_id: source.documentId,
    },
  ]
    .filter((citation) => citation.document_id === source.documentId)
    .sort((left, right) => left.marker - right.marker);

  return sameDocument
    .filter((citation) => {
      if (seen.has(citation.marker)) return false;
      seen.add(citation.marker);
      return true;
    })
    .map(citationSource);
}

/** citationSelection is source with its answer's sibling sources filled in. */
export function citationSelection(
  source: SourceRef,
  citations: Citation[],
): SelectedSource {
  return { ...source, siblings: citationSiblings(source, citations) };
}

type CitationSegment = Extract<
  ReturnType<typeof markerSegments>[number],
  { type: 'citation' }
>;

function citationNode(segment: CitationSegment): Text {
  return {
    type: 'text',
    value: segment.text,
    data: {
      hName: 'cite',
      hProperties: {
        [CITATION_ATTRIBUTES.marker]: String(segment.marker),
        [CITATION_ATTRIBUTES.chunkId]: segment.chunkId,
        [CITATION_ATTRIBUTES.documentId]: segment.documentId,
      },
    },
  };
}

const MARKER_LIST = /^\d+(?:\s*,\s*\d+)*$/;

function referenceCitationSegments(
  node: LinkReference,
  citations: Citation[],
): ReturnType<typeof markerSegments> | undefined {
  const label = node.label ?? node.identifier;
  if (!MARKER_LIST.test(label)) return undefined;

  const segments = markerSegments(`[${label}]`, citations);
  return segments.some((segment) => segment.type === 'citation') ? segments : undefined;
}

function splitTextNodes(parent: Parent, citations: Citation[], inLink: boolean): void {
  const children: Parent['children'] = [];

  for (let index = 0; index < parent.children.length; index += 1) {
    const child = parent.children[index];

    if (child.type === 'linkReference' && !inLink) {
      const segments = referenceCitationSegments(child, citations);
      if (segments) {
        for (const segment of segments) {
          children.push(
            segment.type === 'citation'
              ? citationNode(segment)
              : { type: 'text', value: segment.text },
          );
        }
        continue;
      }
    }

    if (child.type === 'text') {
      if (inLink) {
        children.push(child);
        continue;
      }
      const next = parent.children[index + 1];
      const followedByOpenParen = next?.type === 'text' && next.value.startsWith('(');
      for (const segment of markerSegments(child.value, citations, followedByOpenParen)) {
        children.push(
          segment.type === 'citation'
            ? citationNode(segment)
            : { type: 'text', value: segment.text },
        );
      }
      continue;
    }

    if ('children' in child) {
      splitTextNodes(
        child as Parent,
        citations,
        inLink || child.type === 'link' || child.type === 'linkReference',
      );
    }
    children.push(child);
  }

  parent.children = children;
}

/**
 * remarkCitations is a remark plugin that turns every cited marker in a text
 * node into a citation element, using the same marker rules as markerSegments.
 * It follows what Markdown renders, not the server's raw code-span scan
 * (`answer_citations.go`): a marker inside code (a fence, an indented block, a
 * tilde fence, or a fence in a blockquote) or inside a link label stays text
 * here, while the server may read it as a citation; escaped brackets render
 * as a marker, an escaped parenthesis as a parenthesis, and a
 * backslash-escaped backtick is literal, while the server sees those escapes.
 * A reference whose label is a cited marker list is the exception: it becomes
 * text and chips here so its source card has a marker.
 */
export function remarkCitations(citations: Citation[]) {
  return (tree: Root): void => {
    splitTextNodes(tree, citations, false);
  };
}
