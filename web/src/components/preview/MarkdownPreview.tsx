import { Markdown } from '../Markdown';
import BlobText from './BlobText';

interface MarkdownPreviewProps {
  blob: Blob;
}

/**
 * MarkdownPreview renders a Markdown Source File as Markdown, without remote
 * images so an untrusted file cannot act as a tracking pixel.
 */
export default function MarkdownPreview({ blob }: MarkdownPreviewProps) {
  return (
    <BlobText blob={blob}>
      {(text) => <Markdown images={false}>{text}</Markdown>}
    </BlobText>
  );
}