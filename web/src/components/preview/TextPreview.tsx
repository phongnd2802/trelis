import { useRef } from 'react';

import { CHUNK_HIGHLIGHT_CLASS, type Utf16Range } from '../../highlight';
import { useScrollToFirstHighlight } from '../../hooks/useScrollToFirstHighlight';
import BlobText from './BlobText';

interface TextPreviewProps {
  blob: Blob;
  highlight?: Utf16Range;
}

interface TextBodyProps {
  text: string;
  highlight?: Utf16Range;
}

/** TextBody renders the text and scrolls its first mark into view once. */
function TextBody({ text, highlight }: TextBodyProps) {
  const preRef = useRef<HTMLPreElement>(null);
  useScrollToFirstHighlight(preRef, highlight);

  return (
    <pre
      ref={preRef}
      className="whitespace-pre-wrap break-words font-mono text-sm"
    >
      {highlight ? (
        <>
          {text.slice(0, highlight.start)}
          <mark
            data-chunk-highlight
            className={CHUNK_HIGHLIGHT_CLASS}
          >
            {text.slice(highlight.start, highlight.end)}
          </mark>
          {text.slice(highlight.end)}
        </>
      ) : (
        text
      )}
    </pre>
  );
}

/**
 * TextPreview renders a plain-text Source File as preformatted text, so its
 * contents stay text and no Markdown is applied. It marks highlight when the
 * sheet asked for a Chunk.
 */
export default function TextPreview({ blob, highlight }: TextPreviewProps) {
  return (
    <BlobText blob={blob}>
      {(text) => <TextBody text={text} highlight={highlight} />}
    </BlobText>
  );
}
