import { PREVIEW_MAX_ROWS } from '../../fileTypes';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '../ui/table';

interface TabularPreviewProps {
  rows: readonly (readonly unknown[])[];
}

/** cellText renders one spreadsheet cell as text. */
function cellText(value: unknown): string {
  return value === null || value === undefined ? '' : String(value);
}

/**
 * TabularPreview renders a sheet's first row as its header and the remaining
 * rows as body rows, capped at PREVIEW_MAX_ROWS with a note when it hides any.
 */
export default function TabularPreview({ rows }: TabularPreviewProps) {
  const columnCount = rows.reduce(
    (widest, row) => Math.max(widest, row.length),
    0,
  );
  const [header = [], ...body] = rows;
  const shown = body.slice(0, PREVIEW_MAX_ROWS);
  const hidden = body.length - shown.length;
  const columns = Array.from({ length: columnCount }, (_, index) => index);

  return (
    <div className="space-y-2">
      <Table>
        <TableHeader>
          <TableRow>
            {columns.map((column) => (
              <TableHead key={column}>{cellText(header[column])}</TableHead>
            ))}
          </TableRow>
        </TableHeader>
        <TableBody>
          {shown.map((row, rowIndex) => (
            <TableRow key={rowIndex}>
              {columns.map((column) => (
                <TableCell key={column}>{cellText(row[column])}</TableCell>
              ))}
            </TableRow>
          ))}
        </TableBody>
      </Table>
      {hidden > 0 && (
        <p className="text-sm text-muted-foreground">
          Showing {PREVIEW_MAX_ROWS.toLocaleString('en-US')} of{' '}
          {body.length.toLocaleString('en-US')} rows
        </p>
      )}
    </div>
  );
}
