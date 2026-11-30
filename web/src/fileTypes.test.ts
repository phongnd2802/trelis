import { describe, expect, it } from 'vitest';

import {
  PREVIEW_MAX_BYTES,
  PREVIEW_MAX_ROWS,
  fileTypeGroup,
  normalizeFileType,
  previewKind,
} from './fileTypes';

describe('fileTypeGroup', () => {
  it.each([
    ['md', 'text'],
    ['markdown', 'text'],
    ['txt', 'text'],
    ['pdf', 'pdf'],
    ['doc', 'document'],
    ['docx', 'document'],
    ['docm', 'document'],
    ['odt', 'document'],
    ['rtf', 'document'],
    ['xls', 'spreadsheet'],
    ['xlsx', 'spreadsheet'],
    ['xlsm', 'spreadsheet'],
    ['ods', 'spreadsheet'],
    ['csv', 'spreadsheet'],
    ['ppt', 'presentation'],
    ['pptx', 'presentation'],
    ['pptm', 'presentation'],
    ['odp', 'presentation'],
    ['epub', 'ebook'],
    ['zip', 'other'],
    ['', 'other'],
  ] as const)('maps %s to the %s group', (fileType, group) => {
    expect(fileTypeGroup(fileType)).toBe(group);
  });

  it('normalises the case and a leading dot', () => {
    expect(fileTypeGroup('.PDF')).toBe('pdf');
    expect(fileTypeGroup('TXT')).toBe('text');
  });
});

describe('previewKind', () => {
  it.each([
    ['md', 'markdown'],
    ['markdown', 'markdown'],
    ['txt', 'plain'],
    ['pdf', 'pdf'],
    ['csv', 'csv'],
    ['docx', 'docx'],
    ['docm', 'docx'],
    ['xlsx', 'xlsx'],
    ['xlsm', 'xlsx'],
    ['doc', 'none'],
    ['odt', 'none'],
    ['rtf', 'none'],
    ['xls', 'none'],
    ['ods', 'none'],
    ['ppt', 'none'],
    ['pptx', 'none'],
    ['odp', 'none'],
    ['epub', 'none'],
    ['zip', 'none'],
    ['', 'none'],
  ] as const)('maps %s to the %s renderer', (fileType, kind) => {
    expect(previewKind(fileType)).toBe(kind);
  });

  it('normalises the case and a leading dot', () => {
    expect(previewKind('.XLSX')).toBe('xlsx');
    expect(previewKind('.TXT')).toBe('plain');
  });
});

describe('normalizeFileType', () => {
  it('lowercases a type and drops a leading dot', () => {
    expect(normalizeFileType('.PDF')).toBe('pdf');
    expect(normalizeFileType('  TXT ')).toBe('txt');
  });
});

describe('preview limits', () => {
  it('caps the fetched file at 20 MB', () => {
    expect(PREVIEW_MAX_BYTES).toBe(20 * 1024 * 1024);
  });

  it('caps a sheet at 1,000 rows', () => {
    expect(PREVIEW_MAX_ROWS).toBe(1000);
  });
});
