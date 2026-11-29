/**
 * One Figure a Chunk cites: its ID and the alt text the parser read from the
 * source document.
 */
export interface ChunkFigure {
  id: string;
  alt: string;
}

const FIGURE_LINK =
  /!\[([^\]\n]*)\]\(figure:([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})\)/g;
const SKIPPED_IMAGE_LINK = /!\[([^\]\n]*)\]\(\)/g;

/**
 * figuresInChunk returns the Figures chunk.content cites, in citation order
 * and once each, so the panel shows one image per Figure.
 */
export function figuresInChunk(content: string): ChunkFigure[] {
  const seen = new Set<string>();
  const figures: ChunkFigure[] = [];
  for (const match of content.matchAll(FIGURE_LINK)) {
    const [, alt, id] = match;
    if (seen.has(id)) continue;
    seen.add(id);
    figures.push({ id, alt });
  }
  return figures;
}

/**
 * displayChunkText is the Chunk text as a reader sees it: a kept Figure link
 * becomes [Figure: alt] ([Figure] without alt), and a skipped image becomes
 * [Image: alt] or disappears when it has none. Ordinary Markdown is left as
 * it is.
 */
export function displayChunkText(content: string): string {
  return content
    .replace(FIGURE_LINK, (_link, alt: string) => (alt ? `[Figure: ${alt}]` : '[Figure]'))
    .replace(SKIPPED_IMAGE_LINK, (_link, alt: string) => (alt ? `[Image: ${alt}]` : ''));
}
