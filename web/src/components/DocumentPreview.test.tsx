import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { ApiError, UnauthorizedError } from '../api/client';
import { getDocument, installPdfTestStubs, pdfPage, resolvePdf } from '../test/pdfjs';
import type { DocumentRow } from '../types';
import { DocumentPreview } from './DocumentPreview';

vi.mock('pdfjs-dist', () => import('../test/pdfjs'));

const getDocumentFile = vi.hoisted(() => vi.fn());
vi.mock('../api/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../api/client')>();
  return { ...actual, getDocumentFile };
});

function documentRow(overrides: Partial<DocumentRow> = {}): DocumentRow {
  return {
    id: 'doc-1',
    title: 'Tax Guide',
    file_name: 'tax.md',
    file_type: 'md',
    file_size: 12,
    parse_status: 'completed',
    owned: true,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...overrides,
  };
}

function fileBlob(content: string, type: string): Blob {
  return new Blob([content], { type });
}

const createObjectURL = vi.fn(() => 'blob:file-1');
const revokeObjectURL = vi.fn();

beforeEach(() => {
  installPdfTestStubs();
  createObjectURL.mockClear();
  revokeObjectURL.mockClear();
  getDocumentFile.mockReset();
  getDocument.mockReset();
  resolvePdf([pdfPage({ items: ['PDF page text'] })]);
  Object.defineProperty(URL, 'createObjectURL', {
    configurable: true,
    value: createObjectURL,
  });
  Object.defineProperty(URL, 'revokeObjectURL', {
    configurable: true,
    value: revokeObjectURL,
  });
});

interface RenderOptions {
  document?: DocumentRow;
  onUnauthorized?: () => void;
  onClose?: () => void;
}

function renderPreview({
  document = documentRow(),
  onUnauthorized = vi.fn(),
  onClose = vi.fn(),
}: RenderOptions = {}) {
  const view = render(
    <DocumentPreview
      apiKey="secret"
      document={document}
      onClose={onClose}
      onUnauthorized={onUnauthorized}
    />,
  );
  return { ...view, onUnauthorized, onClose };
}

/** ClosablePreview closes the sheet through onClose, as the page does. */
function ClosablePreview({
  document,
  onUnauthorized = vi.fn(),
}: {
  document: DocumentRow;
  onUnauthorized?: () => void;
}) {
  const [open, setOpen] = useState(true);
  if (!open) return <p>Preview closed</p>;
  return (
    <DocumentPreview
      apiKey="secret"
      document={document}
      onClose={() => setOpen(false)}
      onUnauthorized={onUnauthorized}
    />
  );
}

function stubAnchorClick(): HTMLAnchorElement[] {
  const clicked: HTMLAnchorElement[] = [];
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(
    function (this: HTMLAnchorElement) {
      clicked.push(this);
    },
  );
  return clicked;
}

describe('DocumentPreview', () => {
  it('shows the Document’s file details around the preview', async () => {
    getDocumentFile.mockResolvedValue(
      fileBlob('# Tax rules\n\nPay on time.', 'text/markdown'),
    );
    renderPreview();

    expect(
      await screen.findByRole('heading', { name: 'Tax rules' }, { timeout: 3000 }),
    ).toBeInTheDocument();
    expect(screen.getByText('Tax Guide')).toBeInTheDocument();
    expect(screen.getByText('tax.md · MD · 12 B')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Download' })).toBeEnabled();
  });

  it('downloads an already-previewed file without fetching it again', async () => {
    getDocumentFile.mockResolvedValue(
      fileBlob('# Tax rules', 'text/markdown'),
    );
    const clicked = stubAnchorClick();
    const user = userEvent.setup();
    renderPreview();

    await screen.findByRole('heading', { name: 'Tax rules' });
    await user.click(screen.getByRole('button', { name: 'Download' }));

    await waitFor(() => expect(clicked).toHaveLength(1));
    expect(getDocumentFile).toHaveBeenCalledTimes(1);
    expect(clicked[0]).toHaveAttribute('download', 'tax.md');
  });

  it('downloads a type the view cannot preview by fetching it once', async () => {
    getDocumentFile.mockResolvedValue(
      fileBlob('%PDF-1.4', 'application/pdf'),
    );
    const clicked = stubAnchorClick();
    const user = userEvent.setup();
    renderPreview({
      document: documentRow({ file_name: 'old.doc', file_type: 'doc' }),
    });

    expect(
      await screen.findByText("Preview isn't available for .doc files."),
    ).toBeInTheDocument();
    expect(getDocumentFile).not.toHaveBeenCalled();

    await user.click(screen.getByRole('button', { name: 'Download' }));

    await waitFor(() => expect(clicked).toHaveLength(1));
    expect(getDocumentFile).toHaveBeenCalledWith('secret', 'doc-1');
    expect(clicked[0]).toHaveAttribute('download', 'old.doc');
  });

  it('shows a failed download in the header', async () => {
    getDocumentFile.mockRejectedValueOnce(
      new ApiError('The Source File is unavailable.', 500),
    );
    const user = userEvent.setup();
    renderPreview({
      document: documentRow({ file_name: 'old.doc', file_type: 'doc' }),
    });

    await user.click(screen.getByRole('button', { name: 'Download' }));

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'The Source File is unavailable.',
    );
  });

  it('passes a 401 from Download to onUnauthorized', async () => {
    getDocumentFile.mockRejectedValueOnce(new UnauthorizedError('invalid key'));
    const onUnauthorized = vi.fn();
    const user = userEvent.setup();
    renderPreview({
      document: documentRow({ file_name: 'old.doc', file_type: 'doc' }),
      onUnauthorized,
    });

    await user.click(screen.getByRole('button', { name: 'Download' }));

    await waitFor(() => expect(onUnauthorized).toHaveBeenCalledTimes(1));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('destroys the pdf.js document when the sheet closes', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('%PDF-1.4', 'application/pdf'));
    const { task } = resolvePdf([pdfPage({ items: ['PDF page text'] })]);
    const user = userEvent.setup();
    render(
      <ClosablePreview
        document={documentRow({
          file_name: 'report.pdf',
          file_type: 'pdf',
        })}
      />,
    );

    await screen.findByRole('document', { name: 'Tax Guide PDF' });

    await user.click(screen.getByRole('button', { name: 'Close' }));

    expect(screen.getByText('Preview closed')).toBeInTheDocument();
    expect(task.destroy).toHaveBeenCalled();
  });
});
