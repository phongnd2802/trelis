import readXlsxFile, { readSheetNames } from 'read-excel-file/browser';
import { useEffect, useState } from 'react';

import { LoadingSkeleton } from '../ui/loading-skeleton';
import TabularPreview from './TabularPreview';

interface XlsxPreviewProps {
  blob: Blob;
}

/**
 * XlsxPreview reads an XLSX workbook's sheet names, shows one tab per sheet
 * and reads only the chosen sheet, rendering its first row as the header and
 * the rest as table rows.
 */
export default function XlsxPreview({ blob }: XlsxPreviewProps) {
  const [sheetNames, setSheetNames] = useState<string[] | null>(null);
  const [active, setActive] = useState<string | null>(null);
  const [rows, setRows] = useState<unknown[][] | null>(null);
  const [error, setError] = useState('');

  useEffect(() => {
    let cancelled = false;
    setSheetNames(null);
    setActive(null);
    setRows(null);
    setError('');

    readSheetNames(blob).then(
      (names) => {
        if (cancelled) return;
        setSheetNames(names);
        setActive(names[0] ?? null);
      },
      () => {
        if (!cancelled) setError('Could not read this workbook.');
      },
    );

    return () => {
      cancelled = true;
    };
  }, [blob]);

  useEffect(() => {
    if (!active) {
      setRows(null);
      return;
    }

    let cancelled = false;
    setRows(null);
    setError('');

    readXlsxFile(blob, { sheet: active }).then(
      (data) => {
        if (!cancelled) setRows(data);
      },
      () => {
        if (!cancelled) setError('Could not read this sheet.');
      },
    );

    return () => {
      cancelled = true;
    };
  }, [active, blob]);

  if (error) {
    return (
      <p role="alert" className="text-sm text-destructive">
        {error}
      </p>
    );
  }
  if (!sheetNames) {
    return (
      <LoadingSkeleton
        label="Loading sheets…"
        lines={['h-4 w-28', 'h-3 w-full', 'h-3 w-5/6', 'h-3 w-2/3']}
      />
    );
  }
  if (sheetNames.length === 0) {
    return (
      <p className="text-sm text-muted-foreground">
        This workbook has no sheets.
      </p>
    );
  }

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap gap-1 border-b pb-1">
        {sheetNames.map((name) => (
          <button
            key={name}
            type="button"
            aria-pressed={name === active}
            className={
              name === active
                ? 'rounded-sm bg-muted px-2 py-1 text-sm font-medium text-foreground'
                : 'rounded-sm px-2 py-1 text-sm text-muted-foreground hover:text-foreground'
            }
            onClick={() => setActive(name)}
          >
            {name}
          </button>
        ))}
      </div>
      {rows ? (
        <TabularPreview rows={rows} />
      ) : (
        <LoadingSkeleton
          label="Loading sheet…"
          lines={['h-4 w-full', 'h-3 w-full', 'h-3 w-5/6']}
        />
      )}
    </div>
  );
}
