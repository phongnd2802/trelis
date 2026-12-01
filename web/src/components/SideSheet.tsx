import type { ReactNode } from 'react';

import { useIsMobile } from '@/hooks/use-mobile';
import { Sheet, SheetContent } from './ui/sheet';

interface SideSheetProps {
  /** desktopWidthClass is the sheet's width at md and up. */
  desktopWidthClass: string;
  onClose: () => void;
  children: ReactNode;
}

/**
 * SideSheet is the panel shell shared by the source panel and the Document
 * preview: a non-modal sheet on the right at desktop width, and a modal bottom
 * sheet capped at 85vh at phone width.
 */
export function SideSheet({
  desktopWidthClass,
  onClose,
  children,
}: SideSheetProps) {
  const isMobile = useIsMobile();

  return (
    <Sheet open onOpenChange={(open) => !open && onClose()} modal={isMobile}>
      <SheetContent
        side={isMobile ? 'bottom' : 'right'}
        overlay={isMobile}
        showCloseButton={false}
        onInteractOutside={(event) => {
          if (!isMobile) event.preventDefault();
        }}
        onOpenAutoFocus={(event) => {
          if (!isMobile) event.preventDefault();
        }}
        onCloseAutoFocus={(event) => {
          if (!isMobile) event.preventDefault();
        }}
        className={isMobile ? 'max-h-[85vh]' : desktopWidthClass}
      >
        {children}
      </SheetContent>
    </Sheet>
  );
}