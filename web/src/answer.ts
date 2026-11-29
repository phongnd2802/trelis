import type { Citation } from './types';

/**
 * AnswerSegment is a run of plain answer text or one citation button.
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

type CodeSpan = [start: number, end: number];

// fencedSpans returns the ranges of backtick-fenced blocks, fence lines
// included. An unclosed fence runs to the end of the answer.
function fencedSpans(answer: string): CodeSpan[] {
  const spans: CodeSpan[] = [];
  let fenceStart = -1;
  let fenceLen = 0;

  for (let offset = 0; offset < answer.length; ) {
    let line = answer.slice(offset);
    const newline = line.indexOf('\n');
    if (newline >= 0) line = line.slice(0, newline);
    const trimmed = line.replace(/^[ \t]+/, '');
    let run = 0;
    while (run < trimmed.length && trimmed[run] === '`') run += 1;

    if (fenceStart < 0 && run >= 3) {
      fenceStart = offset;
      fenceLen = run;
    } else if (fenceStart >= 0 && run >= fenceLen && trimmed.slice(run).trim() === '') {
      spans.push([fenceStart, offset + line.length]);
      fenceStart = -1;
    }

    offset += line.length;
    if (offset < answer.length) offset += 1;
  }

  if (fenceStart >= 0) spans.push([fenceStart, answer.length]);
  return spans;
}

function inRanges(spans: CodeSpan[], at: number): boolean {
  return spans.some(([start, end]) => at >= start && at < end);
}

// codeSpans returns the ranges of fenced blocks and inline code spans. An
// inline span closes only with a run of exactly the opening run's length; an
// unmatched backtick run is literal text.
function codeSpans(answer: string): CodeSpan[] {
  const spans = fencedSpans(answer);

  for (let i = 0; i < answer.length; ) {
    if (inRanges(spans, i)) {
      i += 1;
      continue;
    }
    if (answer[i] !== '`') {
      i += 1;
      continue;
    }

    const open = i;
    while (i < answer.length && answer[i] === '`') i += 1;
    const run = i - open;

    let closing = -1;
    for (let j = i; j < answer.length; ) {
      if (inRanges(spans, j)) {
        j += 1;
        continue;
      }
      if (answer[j] !== '`') {
        j += 1;
        continue;
      }
      const closingStart = j;
      while (j < answer.length && answer[j] === '`') j += 1;
      if (j - closingStart === run) {
        closing = j;
        break;
      }
    }

    if (closing < 0) continue;
    spans.push([open, closing]);
    i = closing;
  }

  return spans;
}

/**
 * segmentAnswer splits a Pipeline Answer into plain text and citation buttons.
 * It recognizes [n] and lists such as [1, 3]. A marker inside inline code, a
 * fenced block, or immediately followed by "(" is text, not a citation. In a
 * list, only cited numbers become buttons; the brackets, separators and
 * uncited numbers stay text, and an entirely uncited list stays one text run.
 */
export function segmentAnswer(answer: string, citations: Citation[]): AnswerSegment[] {
  const byMarker = new Map(citations.map((citation) => [citation.marker, citation]));
  const code = codeSpans(answer);
  const segments: AnswerSegment[] = [];
  let text = '';

  const flushText = () => {
    if (text !== '') {
      segments.push({ type: 'text', text });
      text = '';
    }
  };

  const pushCitation = (marker: number, label: string) => {
    const citation = byMarker.get(marker);
    if (!citation) {
      text += label;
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

  for (const match of answer.matchAll(markerPattern)) {
    const start = match.index ?? 0;
    const end = start + match[0].length;
    if (inRanges(code, start) || answer[end] === '(') continue;

    const inner = match[1];
    const numbers = inner.split(',').map((number) => number.trim());
    if (!numbers.some((number) => byMarker.has(Number(number)))) continue;

    text += answer.slice(last, start);

    if (numbers.length === 1) {
      pushCitation(Number(numbers[0]), match[0]);
    } else {
      text += '[';
      const parts = inner.split(/(\s*,\s*)/);
      for (let i = 0; i < parts.length; i += 1) {
        const part = parts[i];
        if (i % 2 === 0) {
          const marker = Number(part);
          if (byMarker.has(marker)) {
            pushCitation(marker, part);
          } else {
            text += part;
          }
        } else {
          text += part;
        }
      }
      text += ']';
    }

    last = end;
  }

  text += answer.slice(last);
  flushText();
  return segments;
}
