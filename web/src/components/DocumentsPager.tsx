import { ChevronLeft, ChevronRight } from 'lucide-react';

import { pageCount, pageItems, pageRange } from '../pagination';
import { Button } from './ui/button';

interface DocumentsPagerProps {
  page: number;
  total: number;
  pageSize: number;
  disabled: boolean;
  onChange: (page: number) => void;
}

/**
 * DocumentsPager moves between the pages of the Documents table, and says
 * which Documents the shown page holds.
 */
export function DocumentsPager({
  page,
  total,
  pageSize,
  disabled,
  onChange,
}: DocumentsPagerProps) {
  const count = pageCount(total, pageSize);
  if (count <= 1) return null;

  const { first, last } = pageRange(page, total, pageSize);

  return (
    <div className="mt-4 flex flex-col items-center gap-2">
      <nav
        aria-label="Pagination"
        className="flex flex-wrap items-center justify-center gap-1"
      >
        <Button
          variant="ghost"
          size="sm"
          aria-label="Previous page"
          disabled={disabled || page <= 1}
          onClick={() => onChange(page - 1)}
        >
          <ChevronLeft />
          Prev
        </Button>
        {pageItems(page, count).map((item, index) =>
          item === 'ellipsis' ? (
            <span
              key={`ellipsis-${index}`}
              aria-hidden="true"
              className="px-1 text-sm text-muted-foreground"
            >
              …
            </span>
          ) : (
            <Button
              key={item}
              variant={item === page ? 'outline' : 'ghost'}
              size="sm"
              className="min-w-8 px-2"
              aria-label={`Page ${item}`}
              aria-current={item === page ? 'page' : undefined}
              disabled={disabled}
              onClick={() => onChange(item)}
            >
              {item}
            </Button>
          ),
        )}
        <Button
          variant="ghost"
          size="sm"
          aria-label="Next page"
          disabled={disabled || page >= count}
          onClick={() => onChange(page + 1)}
        >
          Next
          <ChevronRight />
        </Button>
      </nav>
      <p className="text-sm text-muted-foreground">
        Showing {first}–{last} of {total}
      </p>
    </div>
  );
}
