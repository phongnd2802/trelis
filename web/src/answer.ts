import type { Citation } from './types';

/**
 * AnswerSegment is a run of plain answer text or one citation.
 */
export type AnswerSegment =
  | { type: 'text'; text: string }
  | {
      type: 'citation';
      marker: number;
      chunkId: string;
      documentId: string;
      text: string;
    };

/**
 * markerSegments splits a run of plain answer text into text and citation
 * segments. It recognizes [n] and lists such as [1, 3]. A marker followed by
 * "(" is text, and so is a marker at the end of the run when
 * followedByOpenParen is set. In a list, only cited numbers become citations;
 * the brackets, separators and uncited numbers stay text, and an entirely
 * uncited list stays one text run.
 */
export function markerSegments(
  text: string,
  citations: Citation[],
  followedByOpenParen = false,
): AnswerSegment[] {
  const byMarker = new Map(citations.map((citation) => [citation.marker, citation]));
  const segments: AnswerSegment[] = [];
  let run = '';

  const flushText = () => {
    if (run !== '') {
      segments.push({ type: 'text', text: run });
      run = '';
    }
  };

  const pushCitation = (marker: number, label: string) => {
    const citation = byMarker.get(marker);
    if (!citation) {
      run += label;
      return;
    }
    flushText();
    segments.push({
      type: 'citation',
      marker,
      chunkId: citation.chunk_id,
      documentId: citation.document_id,
      text: label,
    });
  };

  const markerPattern = /\[(\d+(?:\s*,\s*\d+)*)\]/g;
  let last = 0;

  for (const match of text.matchAll(markerPattern)) {
    const start = match.index ?? 0;
    const end = start + match[0].length;
    if (text[end] === '(') continue;
    if (end === text.length && followedByOpenParen) continue;

    const inner = match[1];
    const numbers = inner.split(',').map((number) => number.trim());
    if (!numbers.some((number) => byMarker.has(Number(number)))) continue;

    run += text.slice(last, start);

    if (numbers.length === 1) {
      pushCitation(Number(numbers[0]), match[0]);
    } else {
      run += '[';
      const parts = inner.split(/(\s*,\s*)/);
      for (let i = 0; i < parts.length; i += 1) {
        const part = parts[i];
        if (i % 2 === 0) {
          const marker = Number(part);
          if (byMarker.has(marker)) {
            pushCitation(marker, part);
          } else {
            run += part;
          }
        } else {
          run += part;
        }
      }
      run += ']';
    }

    last = end;
  }

  run += text.slice(last);
  flushText();
  return segments;
}
