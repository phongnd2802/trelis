import Papa from 'papaparse';
import { useEffect, useState } from 'react';

import TabularPreview from './TabularPreview';

interface CsvPreviewProps {
  blob: Blob;
}

/**
 * CsvPreview parses a CSV Source File and renders its first row as the header
 * and the rest as table rows.
 */
export default function CsvPreview({ blob }: CsvPreviewProps) {
  const [rows, setRows] = useState<string[][] | null>(null);
  const [error, setError] = useState('');

  useEffect(() => {
    let cancelled = false;
    setRows(null);
    setError('');

    blob.text().then(
      (text) => {
        if (cancelled) return;
        const result = Papa.parse<string[]>(text, {
          header: false,
          skipEmptyLines: true,
        });
        setRows(result.data);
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
  if (!rows) return null;
  return <TabularPreview rows={rows} />;
}
