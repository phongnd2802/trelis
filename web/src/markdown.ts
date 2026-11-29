const FENCE = /^[ \t]*```[^\n]*$/gm;
const TABLE_DIVIDER = /^[ \t|:-]*-[ \t|:-]*$/gm;
const LINK = /!?\[([^\]]*)\]\([^)]*\)/g;
const HEADING = /^[ \t]*#{1,6}[ \t]+/gm;
const LIST_MARKER = /^[ \t]*(?:[-*+]|\d+\.)[ \t]+/gm;
const QUOTE_MARKER = /^[ \t]*>[ \t]?/gm;

/**
 * previewText is a short plain-text form of Chunk text for a hover preview:
 * common Markdown syntax is stripped and longer text is cut at limit.
 */
export function previewText(text: string, limit = 200): string {
  const plain = text
    .replace(FENCE, ' ')
    .replace(TABLE_DIVIDER, ' ')
    .replace(LINK, '$1')
    .replace(HEADING, '')
    .replace(LIST_MARKER, '')
    .replace(QUOTE_MARKER, '')
    .replace(/[*_~`|]/g, ' ')
    .replace(/\s+/g, ' ')
    .replace(/\s+([.,;:!?])/g, '$1')
    .trim();

  if (plain.length <= limit) return plain;
  return `${plain.slice(0, limit).trimEnd()}…`;
}
