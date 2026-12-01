import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { deferred } from '../test/http';
import { getDocument, installPdfTestStubs, pdfPage, resolvePdf } from '../test/pdfjs';
import { ApiError, UnauthorizedError } from '../api/client';
import { PREVIEW_MAX_BYTES } from '../fileTypes';
import type { ChunkHighlight, DocumentRow } from '../types';
import { DocumentView } from './DocumentView';

const getDocumentFile = vi.hoisted(() => vi.fn());
const getDocumentLayout = vi.hoisted(() => vi.fn());
const getDocumentMarkdown = vi.hoisted(() => vi.fn());
vi.mock('../api/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../api/client')>();
  return { ...actual, getDocumentFile, getDocumentLayout, getDocumentMarkdown };
});

vi.mock('pdfjs-dist', () => import('../test/pdfjs'));

const parseCsv = vi.hoisted(() => vi.fn());
vi.mock('papaparse', () => ({ default: { parse: parseCsv } }));

const renderAsync = vi.hoisted(() => vi.fn());
vi.mock('docx-preview', () => ({ renderAsync }));

const readXlsxFile = vi.hoisted(() => vi.fn());
const readSheetNames = vi.hoisted(() => vi.fn());
vi.mock('read-excel-file/browser', () => ({
  default: readXlsxFile,
  readSheetNames,
}));

const DOCX_TYPE =
  'application/vnd.openxmlformats-officedocument.wordprocessingml.document';
const XLSX_TYPE =
  'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet';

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

/** highlightIn returns the rune range of content inside text. */
function highlightIn(text: string, content: string): ChunkHighlight {
  const before = Array.from(text.slice(0, text.indexOf(content))).length;
  return {
    start: before,
    end: before + Array.from(content).length,
    content,
  };
}

let urlCount = 0;
const createObjectURL = vi.fn<(blob: Blob) => string>(
  () => `blob:preview-${(urlCount += 1)}`,
);
const revokeObjectURL = vi.fn();

beforeEach(() => {
  urlCount = 0;
  installPdfTestStubs();
  createObjectURL.mockClear();
  revokeObjectURL.mockClear();
  getDocumentFile.mockReset();
  getDocumentLayout.mockReset();
  getDocumentMarkdown.mockReset();
  getDocument.mockReset();
  getDocumentLayout.mockResolvedValue(null);
  resolvePdf([pdfPage({ items: ['PDF page text'] })]);
  parseCsv.mockReset();
  renderAsync.mockReset();
  readXlsxFile.mockReset();
  readSheetNames.mockReset();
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
  highlight?: ChunkHighlight;
  onUnauthorized?: () => void;
}

function viewElement({
  document = documentRow(),
  highlight,
  onUnauthorized = vi.fn(),
}: RenderOptions = {}) {
  return (
    <DocumentView
      apiKey="secret"
      document={document}
      highlight={highlight}
      onUnauthorized={onUnauthorized}
    />
  );
}

function renderView(options: RenderOptions = {}) {
  const view = render(viewElement(options));
  return { ...view, onUnauthorized: options.onUnauthorized ?? vi.fn() };
}

describe('DocumentView', () => {
  it('renders a Markdown Source File through the Markdown component', async () => {
    const file = fileBlob('# Tax rules\n\nPay on time.', 'text/markdown');
    getDocumentFile.mockResolvedValue(file);
    renderView();

    expect(
      await screen.findByRole(
        'heading',
        { name: 'Tax rules' },
        { timeout: 3000 },
      ),
    ).toBeInTheDocument();
    expect(screen.getByText('Pay on time.')).toBeInTheDocument();
    expect(getDocumentFile).toHaveBeenCalledWith('secret', 'doc-1');
  });

  it('renders a Markdown image as its alt text in the preview', async () => {
    getDocumentFile.mockResolvedValue(
      fileBlob(
        '![Tracking pixel](https://example.com/pixel.png)',
        'text/markdown',
      ),
    );
    renderView();

    expect(
      await screen.findByText('[image: Tracking pixel]'),
    ).toBeInTheDocument();
    expect(screen.queryByRole('img')).not.toBeInTheDocument();
  });

  it('shows raw HTML in a Markdown Source File as text', async () => {
    getDocumentFile.mockResolvedValue(
      fileBlob(
        '# Notes\n\n<script>alert("x")</script>\n\n<img src=x onerror="alert(1)">',
        'text/markdown',
      ),
    );
    const { container } = renderView();

    expect(await screen.findByRole('heading', { name: 'Notes' })).toBeInTheDocument();
    expect(container.querySelector('script')).toBeNull();
    expect(container.querySelector('img')).toBeNull();
    expect(container.textContent).toContain('<script>alert("x")</script>');
    expect(container.textContent).toContain('<img src=x onerror="alert(1)">');
  });

  it('shows raw HTML in the parsed Markdown as text', async () => {
    const markdown =
      '# Contract\n\n<script>alert("x")</script>\n\n<img src=x onerror="alert(1)">';
    getDocumentFile.mockResolvedValue(fileBlob('docx', DOCX_TYPE));
    getDocumentMarkdown.mockResolvedValue(markdown);
    const { container } = renderView({
      document: documentRow({
        file_name: 'contract.docx',
        file_type: 'docx',
      }),
      highlight: highlightIn(markdown, 'Contract'),
    });

    expect(await screen.findByText(/alert\("x"\)/)).toBeInTheDocument();
    expect(container.querySelector('script')).toBeNull();
    expect(container.querySelector('img')).toBeNull();
    expect(container.textContent).toContain('<script>alert("x")</script>');
    expect(container.textContent).toContain('<img src=x onerror="alert(1)">');
  });

  it('keeps a plain-text Source File in a pre element', async () => {
    getDocumentFile.mockResolvedValue(
      fileBlob('Line one\n<b>not HTML</b>', 'text/plain'),
    );
    renderView({
      document: documentRow({
        title: 'Notes',
        file_name: 'notes.txt',
        file_type: 'txt',
      }),
    });

    const text = await screen.findByText(/Line one/);
    expect(text.tagName).toBe('PRE');
    expect(text).toHaveTextContent('<b>not HTML</b>');
    expect(screen.queryByText('not HTML')).not.toBeInTheDocument();
  });

  it('renders a PDF with pdf.js instead of an iframe', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('%PDF-1.4', 'application/pdf'));
    resolvePdf([pdfPage({ items: ['Report body'] })]);
    renderView({
      document: documentRow({
        title: 'The report',
        file_name: 'report.pdf',
        file_type: 'pdf',
      }),
    });

    expect(
      await screen.findByRole('document', { name: 'The report PDF' }),
    ).toBeInTheDocument();
    expect(await screen.findByText('Report body')).toBeInTheDocument();
    expect(screen.queryByTitle('The report PDF')).not.toBeInTheDocument();
    expect(createObjectURL).not.toHaveBeenCalled();
  });

  it('shows a PNG as an image on a blob URL pinned to image/png', async () => {
    const file = fileBlob('<html>not an image</html>', 'text/html');
    getDocumentFile.mockResolvedValue(file);
    renderView({
      document: documentRow({
        title: 'A scan',
        file_name: 'scan.png',
        file_type: 'png',
      }),
    });

    const image = await screen.findByRole('img', { name: 'A scan' });
    expect(image).toHaveAttribute('src', 'blob:preview-1');
    expect(image).toHaveClass('h-auto', 'max-w-full', 'object-contain');
    const typed = createObjectURL.mock.calls[0][0] as Blob;
    expect(typed.type).toBe('image/png');
  });

  it('pins a JPEG to image/jpeg, never the server Content-Type', async () => {
    getDocumentFile.mockResolvedValue(
      fileBlob('not a jpeg', 'application/octet-stream'),
    );
    renderView({
      document: documentRow({
        title: 'A photo',
        file_name: 'photo.jpg',
        file_type: 'jpg',
      }),
    });

    await screen.findByRole('img', { name: 'A photo' });
    const typed = createObjectURL.mock.calls[0][0] as Blob;
    expect(typed.type).toBe('image/jpeg');
  });

  it('offers a TIFF as Download only', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('II*', 'image/tiff'));
    renderView({
      document: documentRow({ file_name: 'scan.tif', file_type: 'tif' }),
    });

    expect(
      await screen.findByText("Preview isn't available for .tif files."),
    ).toBeInTheDocument();
    expect(screen.queryByRole('img')).not.toBeInTheDocument();
    expect(getDocumentFile).not.toHaveBeenCalled();
  });

  it('revokes an image object URL when the Document changes', async () => {
    const first = deferred<Blob>();
    const second = deferred<Blob>();
    getDocumentFile.mockImplementation((_key: string, id: string) =>
      id === 'doc-1' ? first.promise : second.promise,
    );
    const view = renderView({
      document: documentRow({
        id: 'doc-1',
        file_name: 'one.png',
        file_type: 'png',
      }),
    });

    await act(async () => {
      first.resolve(fileBlob('one', 'text/html'));
    });
    await screen.findByRole('img', { name: 'Tax Guide' });
    const url = createObjectURL.mock.results[0].value as string;

    view.rerender(
      viewElement({
        document: documentRow({
          id: 'doc-2',
          title: 'Second',
          file_name: 'two.png',
          file_type: 'png',
        }),
      }),
    );

    await waitFor(() => expect(revokeObjectURL).toHaveBeenCalledWith(url));
    await act(async () => {
      second.resolve(fileBlob('two', 'text/html'));
    });
    expect(
      await screen.findByRole('img', { name: 'Second' }),
    ).toBeInTheDocument();
  });

  it('parses CSV rows with the first row as the header', async () => {
    const text = 'Name,Qty\nWidget,2\nGadget,5';
    getDocumentFile.mockResolvedValue(fileBlob(text, 'text/csv'));
    parseCsv.mockReturnValue({
      data: [
        ['Name', 'Qty'],
        ['Widget', '2'],
        ['Gadget', '5'],
      ],
    });
    renderView({
      document: documentRow({ file_name: 'stock.csv', file_type: 'csv' }),
    });

    expect(
      await screen.findByRole('columnheader', { name: 'Name' }),
    ).toBeInTheDocument();
    expect(screen.getByRole('cell', { name: 'Widget' })).toBeInTheDocument();
    expect(screen.getByRole('cell', { name: '5' })).toBeInTheDocument();
    expect(parseCsv).toHaveBeenCalledWith(text, {
      header: false,
      skipEmptyLines: true,
    });
  });

  it('caps a sheet at 1,000 rows and says how many it shows', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('csv', 'text/csv'));
    const rows = [
      ['Name'],
      ...Array.from({ length: 1001 }, (_, index) => [`row ${index + 1}`]),
    ];
    parseCsv.mockReturnValue({ data: rows });
    renderView({
      document: documentRow({ file_name: 'long.csv', file_type: 'csv' }),
    });

    expect(await screen.findByText('row 1000')).toBeInTheDocument();
    expect(screen.queryByText('row 1001')).not.toBeInTheDocument();
    expect(
      screen.getByText('Showing 1,000 of 1,001 rows'),
    ).toBeInTheDocument();
  });

  it('shows one tab per XLSX sheet and reads only the chosen sheet', async () => {
    const file = fileBlob('xlsx', XLSX_TYPE);
    getDocumentFile.mockResolvedValue(file);
    readSheetNames.mockResolvedValue(['Revenue', 'Costs']);
    readXlsxFile.mockImplementation(
      (_blob: unknown, options?: { sheet?: string }) =>
        Promise.resolve(
          options?.sheet === 'Costs'
            ? [
                ['Item', 'Cost'],
                ['Rent', '5'],
              ]
            : [
                ['Month', 'Total'],
                ['Jan', '10'],
              ],
        ),
    );
    const user = userEvent.setup();
    renderView({
      document: documentRow({ file_name: 'book.xlsx', file_type: 'xlsx' }),
    });

    expect(
      await screen.findByRole('button', { name: 'Revenue' }),
    ).toHaveAttribute('aria-pressed', 'true');
    expect(await screen.findByText('Jan')).toBeInTheDocument();
    expect(readSheetNames).toHaveBeenCalledWith(file);
    expect(readXlsxFile).toHaveBeenCalledWith(file, { sheet: 'Revenue' });

    await user.click(screen.getByRole('button', { name: 'Costs' }));

    expect(await screen.findByText('Rent')).toBeInTheDocument();
    expect(screen.queryByText('Jan')).not.toBeInTheDocument();
    expect(readXlsxFile).toHaveBeenCalledWith(file, { sheet: 'Costs' });
    expect(
      screen.getByRole('button', { name: 'Costs' }),
    ).toHaveAttribute('aria-pressed', 'true');
  });

  it('shows a loading state while a sheet is read and ignores a superseded read', async () => {
    const file = fileBlob('xlsx', XLSX_TYPE);
    getDocumentFile.mockResolvedValue(file);
    readSheetNames.mockResolvedValue(['Revenue', 'Costs']);
    const costs = deferred<unknown[][]>();
    readXlsxFile.mockImplementation(
      (_blob: unknown, options?: { sheet?: string }) =>
        options?.sheet === 'Costs'
          ? costs.promise
          : Promise.resolve([
              ['Month', 'Total'],
              ['Jan', '10'],
            ]),
    );
    const user = userEvent.setup();
    renderView({
      document: documentRow({ file_name: 'book.xlsx', file_type: 'xlsx' }),
    });

    expect(await screen.findByText('Jan')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Costs' }));

    expect(screen.getByText('Loading sheet…')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Revenue' }));
    expect(await screen.findByText('Jan')).toBeInTheDocument();

    await act(async () => {
      costs.resolve([
        ['Item', 'Cost'],
        ['Rent', '5'],
      ]);
    });

    expect(screen.getByText('Jan')).toBeInTheDocument();
    expect(screen.queryByText('Rent')).not.toBeInTheDocument();
  });

  it('caps an XLSX sheet at 1,000 rows and says how many it shows', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('xlsx', XLSX_TYPE));
    readSheetNames.mockResolvedValue(['Revenue']);
    readXlsxFile.mockResolvedValue([
      ['Name'],
      ...Array.from({ length: 1001 }, (_, index) => [`row ${index + 1}`]),
    ]);
    renderView({
      document: documentRow({ file_name: 'long.xlsx', file_type: 'xlsx' }),
    });

    expect(await screen.findByText('row 1000')).toBeInTheDocument();
    expect(screen.queryByText('row 1001')).not.toBeInTheDocument();
    expect(
      screen.getByText('Showing 1,000 of 1,001 rows'),
    ).toBeInTheDocument();
  });

  it('says a workbook has no sheets', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('xlsx', XLSX_TYPE));
    readSheetNames.mockResolvedValue([]);
    renderView({
      document: documentRow({ file_name: 'empty.xlsx', file_type: 'xlsx' }),
    });

    expect(
      await screen.findByText('This workbook has no sheets.'),
    ).toBeInTheDocument();
    expect(readXlsxFile).not.toHaveBeenCalled();
  });

  it('shows a failed workbook read', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('xlsx', XLSX_TYPE));
    readSheetNames.mockRejectedValue(new Error('bad workbook'));
    renderView({
      document: documentRow({ file_name: 'broken.xlsx', file_type: 'xlsx' }),
    });

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Could not read this workbook.',
    );
  });

  it('shows a failed sheet read', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('xlsx', XLSX_TYPE));
    readSheetNames.mockResolvedValue(['Revenue']);
    readXlsxFile.mockRejectedValue(new Error('bad sheet'));
    renderView({
      document: documentRow({ file_name: 'broken.xlsx', file_type: 'xlsx' }),
    });

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Could not read this sheet.',
    );
  });

  it('renders DOCX links safely in a shadow root and keeps its styles out of the page', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('docx', DOCX_TYPE));
    renderAsync.mockImplementation(
      async (
        _blob: Blob,
        body: HTMLElement,
        styleContainer: HTMLElement,
      ) => {
        const style = document.createElement('style');
        style.setAttribute('data-docx-preview', 'true');
        style.textContent = '.docx { color: red }';
        styleContainer.appendChild(style);
        body.innerHTML =
          '<div class="docx-wrapper" style="display: flex; flex-direction: column; align-items: center">' +
          '<section class="docx" style="margin-left: -100px; margin-right: -100px">' +
          '<p>Signed copy</p>' +
          '<a href="https://example.com/contract">Contract</a>' +
          '<a href="http://example.com/plain">Plain HTTP</a>' +
          '<a href="mailto:legal@example.com">Mail</a>' +
          '<a href="javascript:alert(1)">Script</a>' +
          '<a href="data:text/plain,hello">Data</a>' +
          '</section></div>';
      },
    );
    const view = renderView({
      document: documentRow({ file_name: 'contract.docx', file_type: 'docx' }),
    });

    const host = await waitFor(() => {
      const element = document.querySelector<HTMLElement>(
        '[data-slot="docx-preview"]',
      );
      if (!element?.shadowRoot) throw new Error('shadow root not ready');
      return element;
    });
    const shadow = host.shadowRoot as ShadowRoot;

    const wrapper = shadow.querySelector('.docx-wrapper') as HTMLElement;
    expect(wrapper.style.alignItems).toBe('flex-start');
    const page = shadow.querySelector('section.docx') as HTMLElement;
    expect(page.style.marginLeft).toBe('0px');
    expect(page.style.marginRight).toBe('0px');

    expect(shadow.querySelector('style[data-docx-preview]')).not.toBeNull();
    expect(document.head.querySelector('style[data-docx-preview]')).toBeNull();
    expect(document.body.querySelector('style[data-docx-preview]')).toBeNull();
    const styleContainer = renderAsync.mock.calls[0][2] as HTMLElement;
    expect(styleContainer).toHaveAttribute('data-docx-styles', 'true');
    expect(styleContainer).not.toBe(shadow);
    expect(shadow.contains(styleContainer)).toBe(true);
    expect(
      styleContainer.querySelector('style[data-docx-preview]'),
    ).not.toBeNull();

    const link = (name: string): HTMLAnchorElement => {
      const anchor = Array.from(
        shadow.querySelectorAll<HTMLAnchorElement>('a'),
      ).find((element) => element.textContent === name);
      expect(anchor).toBeDefined();
      return anchor as HTMLAnchorElement;
    };
    for (const name of ['Contract', 'Plain HTTP', 'Mail']) {
      expect(link(name)).toHaveAttribute('target', '_blank');
      expect(link(name)).toHaveAttribute('rel', 'noopener noreferrer');
    }
    expect(link('Script').hasAttribute('href')).toBe(false);
    expect(link('Script').hasAttribute('target')).toBe(false);
    expect(link('Script')).toHaveTextContent('Script');
    expect(link('Data').hasAttribute('href')).toBe(false);
    expect(link('Data').hasAttribute('target')).toBe(false);

    expect(renderAsync).toHaveBeenCalledWith(
      expect.any(Blob),
      expect.any(HTMLElement),
      styleContainer,
      { inWrapper: true, ignoreWidth: false },
    );

    view.unmount();
    expect(shadow.childNodes).toHaveLength(0);
  });

  it('shows a failed DOCX render', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('docx', DOCX_TYPE));
    renderAsync.mockRejectedValueOnce(new Error('bad document'));
    renderView({
      document: documentRow({ file_name: 'broken.docx', file_type: 'docx' }),
    });

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Could not render this document.',
    );
  });

  it('shows a failed CSV read', async () => {
    getDocumentFile.mockResolvedValue({
      text: () => Promise.reject(new Error('unreadable')),
    } as unknown as Blob);
    renderView({
      document: documentRow({ file_name: 'broken.csv', file_type: 'csv' }),
    });

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Could not read this file.',
    );
  });

  it('shows a failed Markdown read', async () => {
    getDocumentFile.mockResolvedValue({
      text: () => Promise.reject(new Error('unreadable')),
    } as unknown as Blob);
    renderView();

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Could not read this file.',
    );
  });

  it('says a type it cannot preview is not available', async () => {
    renderView({
      document: documentRow({ file_name: 'old.doc', file_type: 'doc' }),
    });

    expect(
      await screen.findByText("Preview isn't available for .doc files."),
    ).toBeInTheDocument();
    expect(getDocumentFile).not.toHaveBeenCalled();
  });

  it('shows a failed fetch with Retry and renders the retried file', async () => {
    getDocumentFile
      .mockRejectedValueOnce(new ApiError('The Source File is unavailable.', 500))
      .mockResolvedValueOnce(fileBlob('# Recovered', 'text/markdown'));
    const user = userEvent.setup();
    renderView();

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'The Source File is unavailable.',
    );
    await user.click(screen.getByRole('button', { name: 'Retry' }));

    expect(
      await screen.findByRole('heading', { name: 'Recovered' }),
    ).toBeInTheDocument();
    expect(getDocumentFile).toHaveBeenCalledTimes(2);
  });

  it('passes a 401 to onUnauthorized instead of showing it', async () => {
    getDocumentFile.mockRejectedValueOnce(new UnauthorizedError('invalid key'));
    const onUnauthorized = vi.fn();
    renderView({ onUnauthorized });

    await waitFor(() => expect(onUnauthorized).toHaveBeenCalledTimes(1));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('does not fetch a Source File over 20 MB', async () => {
    const file = fileBlob('%PDF-1.4', 'application/pdf');
    getDocumentFile.mockResolvedValue(file);
    renderView({
      document: documentRow({
        file_name: 'huge.pdf',
        file_type: 'pdf',
        file_size: PREVIEW_MAX_BYTES + 1,
      }),
    });

    expect(
      await screen.findByText(/over the 20 MB preview limit/),
    ).toBeInTheDocument();
    expect(getDocumentFile).not.toHaveBeenCalled();
  });

  it('opens a highlighted PDF over 20 MB on Parsed', async () => {
    const markdown = '# Report\n\nThe cited paragraph.';
    getDocumentMarkdown.mockResolvedValue(markdown);
    renderView({
      document: documentRow({
        file_name: 'huge.pdf',
        file_type: 'pdf',
        file_size: PREVIEW_MAX_BYTES + 1,
        parser: 'docling',
      }),
      highlight: highlightIn(markdown, 'The cited paragraph.'),
    });

    expect(
      await screen.findByRole('radio', { name: 'Parsed' }),
    ).toHaveAttribute('aria-checked', 'true');
    expect(await screen.findByText('The cited paragraph.')).toHaveAttribute(
      'data-chunk-highlight',
    );
    expect(getDocumentFile).not.toHaveBeenCalled();
    expect(getDocumentLayout).not.toHaveBeenCalled();
  });

  it('ignores a stale fetch when the Document changes before it lands', async () => {
    const first = deferred<Blob>();
    getDocumentFile.mockImplementation((_key: string, id: string) =>
      id === 'doc-1'
        ? first.promise
        : Promise.resolve(fileBlob('# Later document', 'text/markdown')),
    );
    const view = renderView({
      document: documentRow({ file_name: 'report.pdf', file_type: 'pdf' }),
    });

    view.rerender(
      viewElement({
        document: documentRow({
          id: 'doc-2',
          title: 'Later',
          file_name: 'later.md',
          file_type: 'md',
        }),
      }),
    );

    expect(
      await screen.findByRole('heading', { name: 'Later document' }),
    ).toBeInTheDocument();

    await act(async () => {
      first.resolve(fileBlob('%PDF-1.4', 'application/pdf'));
    });

    expect(
      screen.getByRole('heading', { name: 'Later document' }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole('document', { name: 'Tax Guide PDF' }),
    ).not.toBeInTheDocument();
    expect(createObjectURL).not.toHaveBeenCalled();
  });

  it('fetches the parsed Markdown lazily and keeps it for the next switch', async () => {
    getDocumentFile.mockResolvedValue(
      fileBlob('# Original title', 'text/markdown'),
    );
    getDocumentMarkdown.mockResolvedValue('# Parsed title\n\nParsed body.');
    const user = userEvent.setup();
    renderView();

    expect(
      await screen.findByRole('heading', { name: 'Original title' }),
    ).toBeInTheDocument();
    expect(screen.getByRole('radiogroup', { name: 'View' })).toBeInTheDocument();
    expect(getDocumentMarkdown).not.toHaveBeenCalled();

    await user.click(screen.getByRole('radio', { name: 'Parsed' }));

    expect(
      await screen.findByRole('heading', { name: 'Parsed title' }),
    ).toBeInTheDocument();
    expect(screen.getByText('Parsed body.')).toBeInTheDocument();

    await user.click(screen.getByRole('radio', { name: 'Original' }));
    expect(
      await screen.findByRole('heading', { name: 'Original title' }),
    ).toBeInTheDocument();

    await user.click(screen.getByRole('radio', { name: 'Parsed' }));
    expect(
      await screen.findByRole('heading', { name: 'Parsed title' }),
    ).toBeInTheDocument();
    expect(getDocumentMarkdown).toHaveBeenCalledTimes(1);
    expect(getDocumentMarkdown).toHaveBeenCalledWith('secret', 'doc-1');
  });

  it('falls back to the Source File and calls out a Chunk whose parsed text was never stored', async () => {
    getDocumentMarkdown.mockRejectedValue(
      new ApiError('markdown not stored', 404),
    );
    const user = userEvent.setup();
    renderView({
      document: documentRow({ file_name: 'slides.pptx', file_type: 'pptx' }),
      highlight: { start: 0, end: 12, content: 'Cited words.' },
    });

    expect(
      screen.getByRole('radio', { name: 'Parsed' }),
    ).toHaveAttribute('aria-checked', 'true');
    expect(
      await screen.findByText("Preview isn't available for .pptx files."),
    ).toBeInTheDocument();
    expect(screen.getByRole('radio', { name: 'Original' })).toHaveAttribute(
      'aria-checked',
      'true',
    );
    expect(screen.getByText('Cited Chunk')).toBeInTheDocument();
    expect(screen.getByText('Cited words.')).toBeInTheDocument();
    expect(
      screen.queryByText(
        "Parsed text isn't available for this Document (ingested before it was kept)",
      ),
    ).not.toBeInTheDocument();

    await user.click(screen.getByRole('radio', { name: 'Parsed' }));
    expect(
      await screen.findByText(
        "Parsed text isn't available for this Document (ingested before it was kept)",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText('Cited Chunk')).not.toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: 'Retry' }),
    ).not.toBeInTheDocument();

    await user.click(screen.getByRole('radio', { name: 'Original' }));
    expect(screen.getByText('Cited Chunk')).toBeInTheDocument();
    expect(getDocumentMarkdown).toHaveBeenCalledTimes(1);
  });

  it('calls out a Chunk on Parsed when its offsets are stale', async () => {
    getDocumentMarkdown.mockResolvedValue('The current parsed text.');
    renderView({
      document: documentRow({ file_name: 'slides.pptx', file_type: 'pptx' }),
      highlight: { start: 4, end: 11, content: 'old text' },
    });

    expect(await screen.findByText('Cited Chunk')).toBeInTheDocument();
    expect(screen.getByText('old text')).toBeInTheDocument();
    expect(document.querySelector('mark')).toBeNull();
  });

  it('does not call out the Chunk on the Source File when Parsed marks it', async () => {
    const markdown = '# Slide notes\n\nCited slide text.';
    getDocumentMarkdown.mockResolvedValue(markdown);
    const user = userEvent.setup();
    renderView({
      document: documentRow({ file_name: 'slides.pptx', file_type: 'pptx' }),
      highlight: highlightIn(markdown, 'Cited slide text.'),
    });

    expect(
      await screen.findByText('Cited slide text.'),
    ).toHaveAttribute('data-chunk-highlight');

    await user.click(screen.getByRole('radio', { name: 'Original' }));

    expect(
      screen.getByText("Preview isn't available for .pptx files."),
    ).toBeInTheDocument();
    expect(screen.queryByText('Cited slide text.')).not.toBeInTheDocument();
  });

  it('retries a parsed fetch that failed', async () => {
    getDocumentFile.mockResolvedValue(
      fileBlob('# Tax rules', 'text/markdown'),
    );
    getDocumentMarkdown
      .mockRejectedValueOnce(
        new ApiError('The parsed text is unavailable.', 500),
      )
      .mockResolvedValueOnce('# Recovered parsed');
    const user = userEvent.setup();
    renderView();

    await screen.findByRole('heading', { name: 'Tax rules' });
    await user.click(screen.getByRole('radio', { name: 'Parsed' }));

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'The parsed text is unavailable.',
    );
    await user.click(screen.getByRole('button', { name: 'Retry' }));

    expect(
      await screen.findByRole('heading', { name: 'Recovered parsed' }),
    ).toBeInTheDocument();
    expect(getDocumentMarkdown).toHaveBeenCalledTimes(2);
  });

  it('passes a 401 from the parsed fetch to onUnauthorized', async () => {
    getDocumentMarkdown.mockRejectedValueOnce(
      new UnauthorizedError('invalid key'),
    );
    const onUnauthorized = vi.fn();
    renderView({
      document: documentRow({ file_name: 'slides.pptx', file_type: 'pptx' }),
      highlight: { start: 0, end: 5, content: 'Cited' },
      onUnauthorized,
    });

    await waitFor(() => expect(onUnauthorized).toHaveBeenCalledTimes(1));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('opens a Markdown Document on its Source File and marks the highlighted text', async () => {
    const text = '# Tax rules\n\nThe tax is due on time.';
    getDocumentFile.mockResolvedValue(fileBlob(text, 'text/markdown'));
    renderView({ highlight: highlightIn(text, 'The tax is due') });

    expect(
      await screen.findByRole('heading', { name: 'Tax rules' }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('radio', { name: 'Original' }),
    ).toHaveAttribute('aria-checked', 'true');
    const mark = await screen.findByText('The tax is due');
    expect(mark.tagName).toBe('MARK');
    expect(mark).toHaveAttribute('data-chunk-highlight');
    expect(getDocumentMarkdown).not.toHaveBeenCalled();
  });

  it('marks a highlighted plain-text Document in its pre', async () => {
    const text = 'Line one\nPay the tax.';
    getDocumentFile.mockResolvedValue(fileBlob(text, 'text/plain'));
    renderView({
      document: documentRow({
        title: 'Notes',
        file_name: 'notes.txt',
        file_type: 'txt',
      }),
      highlight: highlightIn(text, 'Pay the tax.'),
    });

    const mark = await screen.findByText('Pay the tax.');
    expect(mark.tagName).toBe('MARK');
    expect(mark.closest('pre')).not.toBeNull();
    expect(getDocumentMarkdown).not.toHaveBeenCalled();
  });

  it('opens a DOCX on Parsed and marks the highlighted text', async () => {
    const markdown = '# Contract\n\nSigned by both parties.';
    getDocumentFile.mockResolvedValue(fileBlob('docx', DOCX_TYPE));
    getDocumentMarkdown.mockResolvedValue(markdown);
    renderView({
      document: documentRow({
        file_name: 'contract.docx',
        file_type: 'docx',
      }),
      highlight: highlightIn(markdown, 'Signed by both'),
    });

    expect(
      screen.getByRole('radio', { name: 'Parsed' }),
    ).toHaveAttribute('aria-checked', 'true');
    const mark = await screen.findByText('Signed by both');
    expect(mark.tagName).toBe('MARK');
    expect(getDocumentMarkdown).toHaveBeenCalledWith('secret', 'doc-1');
    expect(renderAsync).not.toHaveBeenCalled();
  });

  it('opens a type with no file renderer on Parsed and marks the text', async () => {
    const markdown = '# Slide notes\n\nCited slide text.';
    getDocumentMarkdown.mockResolvedValue(markdown);
    renderView({
      document: documentRow({ file_name: 'slides.pptx', file_type: 'pptx' }),
      highlight: highlightIn(markdown, 'Cited slide text.'),
    });

    expect(
      screen.getByRole('radio', { name: 'Parsed' }),
    ).toHaveAttribute('aria-checked', 'true');
    const mark = await screen.findByText('Cited slide text.');
    expect(mark.tagName).toBe('MARK');
    expect(getDocumentFile).not.toHaveBeenCalled();
  });

  it('offers Parsed Markdown for a Source File over the preview limit', async () => {
    const markdown = '# Huge\n\nParsed body.';
    getDocumentMarkdown.mockResolvedValue(markdown);
    const user = userEvent.setup();
    renderView({
      document: documentRow({ file_size: PREVIEW_MAX_BYTES + 1 }),
      highlight: highlightIn(markdown, 'Parsed body.'),
    });

    expect(
      await screen.findByText(/over the 20 MB preview limit/),
    ).toBeInTheDocument();
    expect(getDocumentFile).not.toHaveBeenCalled();

    await user.click(screen.getByRole('radio', { name: 'Parsed' }));

    const mark = await screen.findByText('Parsed body.');
    expect(mark.tagName).toBe('MARK');
    expect(getDocumentFile).not.toHaveBeenCalled();
  });

  it('shows the callout when the highlight offsets are stale', async () => {
    const text = 'The current text.';
    getDocumentFile.mockResolvedValue(fileBlob(text, 'text/markdown'));
    renderView({
      highlight: {
        start: 4,
        end: 17,
        content: 'Old **cited** passage',
      },
    });

    expect(await screen.findByText('Cited Chunk')).toBeInTheDocument();
    expect(screen.getByText('cited').tagName).toBe('STRONG');
    expect(document.querySelector('mark')).toBeNull();
    expect(getDocumentMarkdown).not.toHaveBeenCalled();
  });

  it('scrolls the first highlighted Chunk into view once', async () => {
    const text = '# One\n\nAlpha bravo.\n\nCharlie delta.';
    getDocumentFile.mockResolvedValue(fileBlob(text, 'text/markdown'));
    const scrollIntoView = vi.fn();
    Object.defineProperty(Element.prototype, 'scrollIntoView', {
      configurable: true,
      value: scrollIntoView,
    });
    try {
      renderView({
        highlight: highlightIn(text, 'Alpha bravo.\n\nCharlie delta.'),
      });

      expect(await screen.findByText('Alpha bravo.')).toBeInTheDocument();
      expect(await screen.findByText('Charlie delta.')).toBeInTheDocument();
      await waitFor(() =>
        expect(scrollIntoView).toHaveBeenCalledWith({ block: 'center' }),
      );
      expect(scrollIntoView).toHaveBeenCalledTimes(1);
    } finally {
      delete (Element.prototype as Partial<Element>).scrollIntoView;
    }
  });

  it('moves the mark to a new highlight without fetching the file again', async () => {
    const text = '# Notes\n\nAlpha bravo.\n\nCharlie delta.';
    getDocumentFile.mockResolvedValue(fileBlob(text, 'text/markdown'));
    const view = renderView({
      highlight: highlightIn(text, 'Alpha bravo.'),
    });

    expect(await screen.findByText('Alpha bravo.')).toHaveAttribute(
      'data-chunk-highlight',
    );

    view.rerender(
      viewElement({ highlight: highlightIn(text, 'Charlie delta.') }),
    );

    await waitFor(() =>
      expect(
        screen.getByText('Charlie delta.').closest('mark'),
      ).not.toBeNull(),
    );
    expect(screen.getByText('Alpha bravo.').closest('mark')).toBeNull();
    expect(getDocumentFile).toHaveBeenCalledTimes(1);
  });

  it('moves the mark in the parsed Markdown without fetching it again', async () => {
    const markdown = '# Contract\n\nAlpha bravo.\n\nCharlie delta.';
    getDocumentFile.mockResolvedValue(fileBlob('docx', DOCX_TYPE));
    getDocumentMarkdown.mockResolvedValue(markdown);
    const document = documentRow({
      file_name: 'contract.docx',
      file_type: 'docx',
    });
    const view = renderView({
      document,
      highlight: highlightIn(markdown, 'Alpha bravo.'),
    });

    expect(await screen.findByText('Alpha bravo.')).toHaveAttribute(
      'data-chunk-highlight',
    );

    view.rerender(
      viewElement({
        document,
        highlight: highlightIn(markdown, 'Charlie delta.'),
      }),
    );

    await waitFor(() =>
      expect(
        screen.getByText('Charlie delta.').closest('mark'),
      ).not.toBeNull(),
    );
    expect(screen.getByText('Alpha bravo.').closest('mark')).toBeNull();
    expect(getDocumentFile).toHaveBeenCalledTimes(1);
    expect(getDocumentMarkdown).toHaveBeenCalledTimes(1);
  });

  it('keeps a stored-less Parsed view on the Source File when the highlight moves', async () => {
    getDocumentMarkdown.mockRejectedValue(
      new ApiError('markdown not stored', 404),
    );
    const document = documentRow({
      file_name: 'slides.pptx',
      file_type: 'pptx',
    });
    const view = renderView({
      document,
      highlight: { start: 0, end: 5, content: 'First' },
    });

    expect(
      await screen.findByText("Preview isn't available for .pptx files."),
    ).toBeInTheDocument();

    view.rerender(
      viewElement({
        document,
        highlight: { start: 6, end: 10, content: 'Next' },
      }),
    );

    expect(screen.getByRole('radio', { name: 'Original' })).toHaveAttribute(
      'aria-checked',
      'true',
    );
    expect(await screen.findByText('Next')).toBeInTheDocument();
    expect(screen.getByText('Cited Chunk')).toBeInTheDocument();
  });

  it('destroys the pdf.js document when the view unmounts', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('%PDF-1.4', 'application/pdf'));
    const { task } = resolvePdf([pdfPage({ items: ['PDF page text'] })]);
    const view = renderView({
      document: documentRow({ file_name: 'report.pdf', file_type: 'pdf' }),
    });

    await screen.findByRole('document', { name: 'Tax Guide PDF' });
    view.unmount();

    expect(task.destroy).toHaveBeenCalled();
  });

  it('opens a Docling PDF on Original with the Chunk boxed on its page', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('%PDF-1.4', 'application/pdf'));
    resolvePdf([
      pdfPage({ items: ['page one'] }),
      pdfPage({ items: ['page two'] }),
    ]);
    getDocumentLayout.mockResolvedValue([
      {
        start: 0,
        end: 12,
        page: 2,
        bbox: { l: 10, t: 20, r: 110, b: 40, coord_origin: 'TOPLEFT' },
      },
    ]);
    renderView({
      document: documentRow({
        file_name: 'scan.pdf',
        file_type: 'pdf',
        parser: 'docling',
      }),
      highlight: { start: 0, end: 12, content: 'Cited words.', pages: [2] },
    });

    expect(
      await screen.findByRole('radio', { name: 'Original' }),
    ).toHaveAttribute('aria-checked', 'true');
    expect(getDocumentLayout).toHaveBeenCalledWith('secret', 'doc-1');
    const page = await screen.findByRole('group', { name: 'Page 2' });
    await waitFor(() =>
      expect(
        page.querySelector('[data-pdf-highlight="box"]'),
      ).not.toBeNull(),
    );
    expect(
      screen.queryByText(/Couldn't place this Chunk/),
    ).not.toBeInTheDocument();
  });

  it('opens an anydoc PDF on Original and marks the matched text', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('%PDF-1.4', 'application/pdf'));
    resolvePdf([pdfPage({ items: ['Alpha bravo', 'charlie delta'] })]);
    renderView({
      document: documentRow({
        file_name: 'text.pdf',
        file_type: 'pdf',
        parser: 'anydoc',
      }),
      highlight: { start: 0, end: 19, content: 'Alpha bravo charlie' },
    });

    expect(
      await screen.findByRole('radio', { name: 'Original' }),
    ).toHaveAttribute('aria-checked', 'true');
    await waitFor(() => {
      const marks = document.querySelectorAll('[data-pdf-highlight="text"]');
      expect(marks.length).toBeGreaterThan(0);
    });
    expect(getDocumentLayout).not.toHaveBeenCalled();
  });

  it('falls back to Parsed with a note when no PDF text matches', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('%PDF-1.4', 'application/pdf'));
    resolvePdf([pdfPage({ items: ['The weather is fine.'] })]);
    const markdown = '# Report\n\nThe cited passage about taxes.';
    getDocumentMarkdown.mockResolvedValue(markdown);
    renderView({
      document: documentRow({
        file_name: 'text.pdf',
        file_type: 'pdf',
        parser: 'anydoc',
      }),
      highlight: highlightIn(markdown, 'The cited passage about taxes.'),
    });

    await waitFor(() =>
      expect(screen.getByRole('radio', { name: 'Parsed' })).toHaveAttribute(
        'aria-checked',
        'true',
      ),
    );
    expect(
      await screen.findByText(/Couldn't place this Chunk/),
    ).toBeInTheDocument();
    expect(
      (await screen.findByText('The cited passage about taxes.')).closest(
        'mark',
      ),
    ).not.toBeNull();
  });

  it('keeps Original reachable after a text match fails', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('%PDF-1.4', 'application/pdf'));
    resolvePdf([pdfPage({ items: ['The weather is fine.'] })]);
    const markdown = '# Report\n\nThe cited passage about taxes.';
    getDocumentMarkdown.mockResolvedValue(markdown);
    const user = userEvent.setup();
    renderView({
      document: documentRow({
        file_name: 'text.pdf',
        file_type: 'pdf',
        parser: 'anydoc',
      }),
      highlight: highlightIn(markdown, 'The cited passage about taxes.'),
    });

    await waitFor(() =>
      expect(screen.getByRole('radio', { name: 'Parsed' })).toHaveAttribute(
        'aria-checked',
        'true',
      ),
    );

    await user.click(screen.getByRole('radio', { name: 'Original' }));

    expect(
      await screen.findByRole('document', { name: 'Tax Guide PDF' }),
    ).toBeInTheDocument();
    expect(await screen.findByText('The weather is fine.')).toBeInTheDocument();
    expect(screen.getByRole('radio', { name: 'Original' })).toHaveAttribute(
      'aria-checked',
      'true',
    );
    expect(
      screen.queryByText(/Couldn't place this Chunk/),
    ).not.toBeInTheDocument();
  });

  it('falls back to Parsed when no layout box overlaps the Chunk', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('%PDF-1.4', 'application/pdf'));
    getDocumentLayout.mockResolvedValue([
      {
        start: 100,
        end: 110,
        page: 1,
        bbox: { l: 0, t: 0, r: 10, b: 10, coord_origin: 'TOPLEFT' },
      },
    ]);
    const markdown = '# Report\n\nCited words.';
    getDocumentMarkdown.mockResolvedValue(markdown);
    renderView({
      document: documentRow({
        file_name: 'scan.pdf',
        file_type: 'pdf',
        parser: 'docling',
      }),
      highlight: highlightIn(markdown, 'Cited words.'),
    });

    await waitFor(() =>
      expect(screen.getByRole('radio', { name: 'Parsed' })).toHaveAttribute(
        'aria-checked',
        'true',
      ),
    );
    expect(
      await screen.findByText(/Couldn't place this Chunk/),
    ).toBeInTheDocument();
  });

  it('falls back to Parsed when a Docling layout is not stored', async () => {
    getDocumentFile.mockResolvedValue(fileBlob('%PDF-1.4', 'application/pdf'));
    getDocumentLayout.mockResolvedValue(null);
    const markdown = '# Report\n\nCited words.';
    getDocumentMarkdown.mockResolvedValue(markdown);
    renderView({
      document: documentRow({
        file_name: 'scan.pdf',
        file_type: 'pdf',
        parser: 'docling',
      }),
      highlight: highlightIn(markdown, 'Cited words.'),
    });

    await waitFor(() =>
      expect(screen.getByRole('radio', { name: 'Parsed' })).toHaveAttribute(
        'aria-checked',
        'true',
      ),
    );
    expect(
      await screen.findByText(/Couldn't place this Chunk/),
    ).toBeInTheDocument();
    expect(await screen.findByText('Cited words.')).toHaveAttribute(
      'data-chunk-highlight',
    );
    expect(getDocumentLayout).toHaveBeenCalledWith('secret', 'doc-1');
  });
});
