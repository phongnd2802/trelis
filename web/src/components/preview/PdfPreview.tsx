interface PdfPreviewProps {
  url: string;
  title: string;
}

/**
 * PdfPreview shows a PDF Source File in the browser's own viewer through an
 * object URL, which the sheet revokes when it closes.
 */
export default function PdfPreview({ url, title }: PdfPreviewProps) {
  return (
    <iframe
      title={`${title} PDF`}
      src={url}
      className="h-full min-h-[70vh] w-full rounded-md border bg-white"
    />
  );
}
