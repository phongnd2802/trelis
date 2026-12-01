import { useEffect, useState } from 'react';

import { IMAGE_MIME_TYPES, normalizeFileType } from '../../fileTypes';

interface ImagePreviewProps {
  blob: Blob;
  fileType: string;
  title: string;
}

/**
 * ImagePreview shows a PNG or JPEG Source File from a blob object URL typed
 * from its file type, never from the server's Content-Type. It loads nothing
 * remote and revokes the URL when it unmounts or the file changes.
 */
export default function ImagePreview({
  blob,
  fileType,
  title,
}: ImagePreviewProps) {
  const mimeType = IMAGE_MIME_TYPES[normalizeFileType(fileType)];
  const [url, setUrl] = useState<string | null>(null);

  useEffect(() => {
    const objectUrl = URL.createObjectURL(new Blob([blob], { type: mimeType }));
    setUrl(objectUrl);
    return () => URL.revokeObjectURL(objectUrl);
  }, [blob, mimeType]);

  if (!url) return null;
  return (
    <img
      src={url}
      alt={title}
      className="h-auto max-w-full object-contain"
    />
  );
}
