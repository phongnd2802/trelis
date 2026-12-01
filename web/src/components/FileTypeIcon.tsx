import {
  BookOpen,
  File,
  FileSpreadsheet,
  FileText,
  FileType,
  Image,
  Presentation,
  type LucideIcon,
} from 'lucide-react';

import { cn } from '@/lib/utils';
import { fileTypeGroup, type FileTypeGroup } from '../fileTypes';

const ICONS: Record<FileTypeGroup, LucideIcon> = {
  text: FileText,
  pdf: FileType,
  document: FileText,
  spreadsheet: FileSpreadsheet,
  presentation: Presentation,
  ebook: BookOpen,
  image: Image,
  other: File,
};

const COLOURS: Record<FileTypeGroup, string> = {
  text: 'text-muted-foreground',
  pdf: 'text-red-600 dark:text-red-400',
  document: 'text-blue-600 dark:text-blue-400',
  spreadsheet: 'text-green-600 dark:text-green-400',
  presentation: 'text-orange-600 dark:text-orange-400',
  ebook: 'text-muted-foreground',
  image: 'text-purple-600 dark:text-purple-400',
  other: 'text-muted-foreground',
};

interface FileTypeIconProps {
  fileType: string;
  className?: string;
}

/**
 * FileTypeIcon shows the icon and colour of a Source File type's group. It is
 * decorative: the type is always named in the surrounding text.
 */
export function FileTypeIcon({ fileType, className }: FileTypeIconProps) {
  const group = fileTypeGroup(fileType);
  const Icon = ICONS[group];
  return (
    <Icon
      aria-hidden="true"
      data-file-type-group={group}
      className={cn('size-4 shrink-0', COLOURS[group], className)}
    />
  );
}
