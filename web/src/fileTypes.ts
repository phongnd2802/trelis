/** FileTypeGroup is the kind of file a Source File type belongs to. */
export type FileTypeGroup =
  | 'text'
  | 'pdf'
  | 'document'
  | 'spreadsheet'
  | 'presentation'
  | 'ebook'
  | 'other';

/** PreviewKind names the renderer a Source File type uses, or none. */
export type PreviewKind =
  | 'markdown'
  | 'plain'
  | 'pdf'
  | 'csv'
  | 'docx'
  | 'xlsx'
  | 'none';

/** PREVIEW_MAX_BYTES is the largest Source File the preview sheet fetches. */
export const PREVIEW_MAX_BYTES = 20 * 1024 * 1024;

/** PREVIEW_MAX_ROWS is the most data rows of a sheet the preview renders. */
export const PREVIEW_MAX_ROWS = 1000;

const GROUPS: Record<string, FileTypeGroup> = {
  md: 'text',
  markdown: 'text',
  txt: 'text',
  pdf: 'pdf',
  doc: 'document',
  docx: 'document',
  docm: 'document',
  odt: 'document',
  rtf: 'document',
  xls: 'spreadsheet',
  xlsx: 'spreadsheet',
  xlsm: 'spreadsheet',
  ods: 'spreadsheet',
  csv: 'spreadsheet',
  ppt: 'presentation',
  pptx: 'presentation',
  pptm: 'presentation',
  odp: 'presentation',
  epub: 'ebook',
};

const PREVIEWS: Record<string, PreviewKind> = {
  md: 'markdown',
  markdown: 'markdown',
  txt: 'plain',
  pdf: 'pdf',
  csv: 'csv',
  docx: 'docx',
  docm: 'docx',
  xlsx: 'xlsx',
  xlsm: 'xlsx',
};

/** normalizeFileType lowercases a file type and drops a leading dot. */
export function normalizeFileType(fileType: string): string {
  return fileType.trim().toLowerCase().replace(/^\./, '');
}

/** fileTypeGroup says which kind of file a Source File type belongs to. */
export function fileTypeGroup(fileType: string): FileTypeGroup {
  return GROUPS[normalizeFileType(fileType)] ?? 'other';
}

/** previewKind names the renderer for a Source File type, or none. */
export function previewKind(fileType: string): PreviewKind {
  return PREVIEWS[normalizeFileType(fileType)] ?? 'none';
}
