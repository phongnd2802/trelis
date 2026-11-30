import { useEffect, useState, type ReactNode } from 'react';

interface BlobTextProps {
  blob: Blob;
  children: (text: string) => ReactNode;
}

/**
 * BlobText reads a Blob as text and renders its children with the text once
 * it arrives, or a read error.
 */
export default function BlobText({ blob, children }: BlobTextProps) {
  const [text, setText] = useState<string | null>(null);
  const [error, setError] = useState('');

  useEffect(() => {
    let cancelled = false;
    setText(null);
    setError('');

    blob.text().then(
      (content) => {
        if (!cancelled) setText(content);
      },
      () => {
        if (!cancelled) setError('Could not read this file.');
      },
    );

    return () => {
      cancelled = true;
    };
  }, [blob]);

  if (error) {
    return (
      <p role="alert" className="text-sm text-destructive">
        {error}
      </p>
    );
  }
  if (text === null) return null;
  return <>{children(text)}</>;
}
