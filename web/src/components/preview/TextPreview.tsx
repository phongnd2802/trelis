import BlobText from './BlobText';

interface TextPreviewProps {
  blob: Blob;
}

/**
 * TextPreview renders a plain-text Source File as preformatted text, so its
 * contents stay text and no Markdown is applied.
 */
export default function TextPreview({ blob }: TextPreviewProps) {
  return (
    <BlobText blob={blob}>
      {(text) => (
        <pre className="whitespace-pre-wrap break-words font-mono text-sm">
          {text}
        </pre>
      )}
    </BlobText>
  );
}
