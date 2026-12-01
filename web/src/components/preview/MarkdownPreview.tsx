import type { Utf16Range } from '../../highlight';
import { Markdown } from '../Markdown';
import BlobText from './BlobText';

interface MarkdownPreviewProps {
  blob: Blob;
  highlight?: Utf16Range;
}

/**
 * MarkdownPreview renders a Markdown Source File as Markdown, without remote
 * images so an untrusted file cannot act as a tracking pixel. It marks
 * highlight when the sheet asked for a Chunk.
 */
export default function MarkdownPreview({
  blob,
  highlight,
}: MarkdownPreviewProps) {
  return (
    <BlobText blob={blob}>
      {(text) => (
        <Markdown images={false} highlight={highlight}>
          {text}
        </Markdown>
      )}
    </BlobText>
  );
}
