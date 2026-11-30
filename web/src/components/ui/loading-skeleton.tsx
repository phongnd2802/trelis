import { cn } from '@/lib/utils';
import { Skeleton } from './skeleton';

interface LoadingSkeletonProps {
  /** label is the visually-hidden description of what is loading. */
  label: string;
  /** lines are the width and height classes of each placeholder shape. */
  lines: readonly string[];
  className?: string;
}

/**
 * LoadingSkeleton renders one or more placeholder shapes with a visually
 * hidden label, so a loading state has a shape and an accessible name.
 */
export function LoadingSkeleton({ label, lines, className }: LoadingSkeletonProps) {
  return (
    <>
      <div className={cn('space-y-2', className)} aria-hidden="true">
        {lines.map((line, index) => (
          <Skeleton key={index} className={cn('h-3', line)} />
        ))}
      </div>
      <span className="sr-only">{label}</span>
    </>
  );
}
