import { cn } from '@/lib/utils';
import { Skeleton } from './skeleton';

interface LoadingSkeletonProps {
  /**
   * label is the visually-hidden description of what is loading, or omitted
   * when another element already names the state.
   */
  label?: string;
  /** lines are the width and height classes of each placeholder shape. */
  lines: readonly string[];
  className?: string;
}

/**
 * LoadingSkeleton renders one or more placeholder shapes with an optional
 * visually hidden label, so a loading state has a shape and an accessible
 * name when nothing else names it.
 */
export function LoadingSkeleton({ label, lines, className }: LoadingSkeletonProps) {
  return (
    <>
      <div className={cn('space-y-2', className)} aria-hidden="true">
        {lines.map((line, index) => (
          <Skeleton key={index} className={cn('h-3', line)} />
        ))}
      </div>
      {label && <span className="sr-only">{label}</span>}
    </>
  );
}
