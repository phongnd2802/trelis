import { render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  GlobalWorkerOptions,
  getDocument,
  installPdfTestStubs,
  pdfDocument,
  pdfPage,
  resolvePdf,
} from '../../test/pdfjs';
import PdfPreview, { type PdfHighlight } from './PdfPreview';

vi.mock('pdfjs-dist', () => import('../../test/pdfjs'));

const PDF = new Blob(['%PDF-1.4'], { type: 'application/pdf' });
const PDF2 = new Blob(['%PDF-1.5'], { type: 'application/pdf' });

function layoutHighlight(page = 1, start = 0): PdfHighlight {
  return {
    kind: 'layout',
    pages: [
      {
        page,
        boxes: [
          {
            start,
            end: start + 5,
            page,
            bbox: {
              l: 10,
              t: 20,
              r: 110,
              b: 40,
              coord_origin: 'TOPLEFT',
            },
          },
        ],
      },
    ],
  };
}

function deferredPdf() {
  let resolve!: (document: ReturnType<typeof pdfDocument>) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<ReturnType<typeof pdfDocument>>(
    (settle, fail) => {
      resolve = settle;
      reject = fail;
    },
  );
  const task = { promise, destroy: vi.fn(async () => {}) };
  getDocument.mockReturnValue(task);
  return { task, resolve, reject };
}

beforeEach(() => {
  getDocument.mockReset();
  installPdfTestStubs();
});

afterEach(() => {
  delete (Element.prototype as Partial<Element>).scrollIntoView;
});

describe('PdfPreview', () => {
  it('renders pages from the blob with pdf.js and a bundled worker', async () => {
    resolvePdf([pdfPage({ items: ['The report'] })]);
    render(<PdfPreview blob={PDF} title="The report" />);

    expect(
      await screen.findByRole('document', { name: 'The report PDF' }),
    ).toBeInTheDocument();
    expect(await screen.findByText('The report')).toBeInTheDocument();
    expect(getDocument).toHaveBeenCalledWith(
      expect.objectContaining({ data: expect.any(Uint8Array) }),
    );
    expect(GlobalWorkerOptions.workerSrc).toContain('pdf.worker');
  });

  it('draws a Docling box on the right page and scrolls to it', async () => {
    resolvePdf([
      pdfPage({ items: ['page one'] }),
      pdfPage({ items: ['page two'] }),
    ]);
    const scrollIntoView = vi.fn();
    Object.defineProperty(Element.prototype, 'scrollIntoView', {
      configurable: true,
      value: scrollIntoView,
    });

    render(
      <PdfPreview
        blob={PDF}
        title="Scanned report"
        highlight={layoutHighlight(2)}
        onHighlight={vi.fn()}
      />,
    );

    const second = await screen.findByRole('group', { name: 'Page 2' });
    const box = await waitFor(() => {
      const drawn = second.querySelector<HTMLElement>(
        '[data-pdf-highlight="box"]',
      );
      if (!drawn) throw new Error('the box is not drawn');
      return drawn;
    });

    expect(box).toHaveAttribute('aria-label', 'Cited Chunk');
    expect(box.style.left).toBe('10px');
    expect(box.style.top).toBe('20px');
    expect(box.style.width).toBe('100px');
    expect(box.style.height).toBe('20px');
    await waitFor(() =>
      expect(scrollIntoView).toHaveBeenCalledWith({ block: 'start' }),
    );
  });

  it('sizes each page placeholder from its own page', async () => {
    resolvePdf([
      pdfPage({ width: 612, height: 792 }),
      pdfPage({ width: 612, height: 1000, items: ['tall page'] }),
    ]);
    render(<PdfPreview blob={PDF} title="Mixed report" />);

    const second = await screen.findByRole('group', { name: 'Page 2' });
    await waitFor(() =>
      expect(second.style.aspectRatio).toBe('612 / 1000'),
    );
  });

  it('reports placed only once the PDF has loaded', async () => {
    const load = deferredPdf();
    const onHighlight = vi.fn();
    render(
      <PdfPreview
        blob={PDF}
        title="Scanned report"
        highlight={layoutHighlight()}
        onHighlight={onHighlight}
      />,
    );

    expect(onHighlight).not.toHaveBeenCalled();
    load.resolve(pdfDocument([pdfPage({ items: ['page'] })]));
    await waitFor(() => expect(onHighlight).toHaveBeenCalledWith('placed'));
    expect(onHighlight).toHaveBeenCalledTimes(1);
  });

  it('reports a new outcome when the highlight changes', async () => {
    resolvePdf([pdfPage({ items: ['page'] })]);
    const onHighlight = vi.fn();
    const view = render(
      <PdfPreview
        blob={PDF}
        title="Scanned report"
        highlight={layoutHighlight(1, 0)}
        onHighlight={onHighlight}
      />,
    );

    await waitFor(() => expect(onHighlight).toHaveBeenCalledTimes(1));
    view.rerender(
      <PdfPreview
        blob={PDF}
        title="Scanned report"
        highlight={layoutHighlight(1, 5)}
        onHighlight={onHighlight}
      />,
    );

    await waitFor(() => expect(onHighlight).toHaveBeenCalledTimes(2));
    expect(onHighlight).toHaveBeenLastCalledWith('placed');
  });

  it('reports a new outcome when the blob changes with the same highlight', async () => {
    const first = {
      promise: Promise.resolve(pdfDocument([pdfPage({ items: ['one'] })])),
      destroy: vi.fn(async () => {}),
    };
    const second = {
      promise: Promise.resolve(pdfDocument([pdfPage({ items: ['two'] })])),
      destroy: vi.fn(async () => {}),
    };
    getDocument.mockReturnValueOnce(first).mockReturnValueOnce(second);
    const onHighlight = vi.fn();
    const view = render(
      <PdfPreview
        blob={PDF}
        title="Scanned report"
        highlight={layoutHighlight()}
        onHighlight={onHighlight}
      />,
    );

    await waitFor(() => expect(onHighlight).toHaveBeenCalledTimes(1));
    view.rerender(
      <PdfPreview
        blob={PDF2}
        title="Scanned report"
        highlight={layoutHighlight()}
        onHighlight={onHighlight}
      />,
    );

    await waitFor(() => expect(onHighlight).toHaveBeenCalledTimes(2));
    expect(first.destroy).toHaveBeenCalled();
  });

  it('reports a failed load as not-found and never as placed', async () => {
    const load = deferredPdf();
    const onHighlight = vi.fn();
    render(
      <PdfPreview
        blob={PDF}
        title="Scanned report"
        highlight={layoutHighlight()}
        onHighlight={onHighlight}
      />,
    );

    load.reject(new Error('boom'));

    await waitFor(() => expect(onHighlight).toHaveBeenCalledWith('not-found'));
    expect(onHighlight).toHaveBeenCalledTimes(1);
    expect(onHighlight).not.toHaveBeenCalledWith('placed');
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Could not open this PDF.',
    );
  });

  it('searches the Chunk pages first and stops at the match', async () => {
    class NoneInView {
      observe(): void {}
      unobserve(): void {}
      disconnect(): void {}
      takeRecords(): IntersectionObserverEntry[] {
        return [];
      }
    }
    vi.stubGlobal('IntersectionObserver', NoneInView);
    const pages = [
      pdfPage({ items: ['first page'] }),
      pdfPage({ items: ['the cited words'] }),
      pdfPage({ items: ['third page'] }),
    ];
    resolvePdf(pages);
    const onHighlight = vi.fn();

    render(
      <PdfPreview
        blob={PDF}
        title="Text report"
        highlight={{
          kind: 'text',
          content: 'the cited words',
          pages: [2],
        }}
        onHighlight={onHighlight}
      />,
    );

    await waitFor(() => expect(onHighlight).toHaveBeenCalledWith('placed'));
    expect(pages[1].getTextContent).toHaveBeenCalled();
    expect(pages[0].getTextContent).not.toHaveBeenCalled();
    expect(pages[2].getTextContent).not.toHaveBeenCalled();
  });

  it('does not reuse a text match for a new Chunk', async () => {
    resolvePdf([pdfPage({ items: ['alpha beta'] })]);
    const onHighlight = vi.fn();
    const view = render(
      <PdfPreview
        blob={PDF}
        title="Text report"
        highlight={{ kind: 'text', content: 'alpha beta' }}
        onHighlight={onHighlight}
      />,
    );

    await waitFor(() => expect(onHighlight).toHaveBeenCalledWith('placed'));
    view.rerender(
      <PdfPreview
        blob={PDF}
        title="Text report"
        highlight={{ kind: 'text', content: 'gamma delta' }}
        onHighlight={onHighlight}
      />,
    );

    await waitFor(() =>
      expect(onHighlight).toHaveBeenLastCalledWith('not-found'),
    );
    expect(onHighlight).toHaveBeenCalledTimes(2);
  });

  it('scrolls to the page a text match is on', async () => {
    resolvePdf([
      pdfPage({ items: ['page one'] }),
      pdfPage({ items: ['the cited words'] }),
    ]);
    const scrollIntoView = vi.fn();
    Object.defineProperty(Element.prototype, 'scrollIntoView', {
      configurable: true,
      value: scrollIntoView,
    });

    render(
      <PdfPreview
        blob={PDF}
        title="Text report"
        highlight={{ kind: 'text', content: 'the cited words' }}
        onHighlight={vi.fn()}
      />,
    );

    await waitFor(() =>
      expect(scrollIntoView).toHaveBeenCalledWith({ block: 'start' }),
    );
  });

  it('marks only the matched characters of the first and last items', async () => {
    resolvePdf([
      pdfPage({ items: ['Alpha bravo', 'charlie delta'] }),
    ]);
    const onHighlight = vi.fn();

    render(
      <PdfPreview
        blob={PDF}
        title="Text report"
        highlight={{ kind: 'text', content: 'bravo charlie' }}
        onHighlight={onHighlight}
      />,
    );

    await waitFor(() => {
      const marks = document.querySelectorAll('[data-pdf-highlight="text"]');
      expect([...marks].map((mark) => mark.textContent)).toEqual([
        'bravo',
        'charlie',
      ]);
    });
    expect(onHighlight).toHaveBeenCalledWith('placed');
  });

  it('reports a Chunk it cannot find and marks nothing', async () => {
    resolvePdf([pdfPage({ items: ['The weather is fine.'] })]);
    const onHighlight = vi.fn();

    render(
      <PdfPreview
        blob={PDF}
        title="Text report"
        highlight={{ kind: 'text', content: 'A cited paragraph about taxes.' }}
        onHighlight={onHighlight}
      />,
    );

    await waitFor(() => expect(onHighlight).toHaveBeenCalledWith('not-found'));
    expect(
      document.querySelector('[data-pdf-highlight="text"]'),
    ).toBeNull();
  });

  it('says so when a page cannot load instead of staying blank', async () => {
    const first = pdfPage({ items: ['one'] });
    const second = pdfPage({ items: ['two'] });
    const document = pdfDocument([first, second]);
    document.getPage.mockImplementation(async (pageNumber: number) => {
      if (pageNumber === 2) throw new Error('boom');
      return first;
    });
    getDocument.mockReturnValue({
      promise: Promise.resolve(document),
      destroy: vi.fn(async () => {}),
    });

    render(<PdfPreview blob={PDF} title="The report" />);

    expect(
      await screen.findByText("Couldn't render this page."),
    ).toBeInTheDocument();
  });

  it('says so when a page render fails instead of staying blank', async () => {
    const page = pdfPage({ items: ['text'] });
    const promise = Promise.reject(new Error('boom'));
    promise.catch(() => {});
    page.render.mockReturnValue({
      promise,
      cancel: vi.fn(),
    });
    resolvePdf([page]);

    render(<PdfPreview blob={PDF} title="The report" />);

    expect(
      await screen.findByText("Couldn't render this page."),
    ).toBeInTheDocument();
  });

  it('says so when the text layer fails instead of staying blank', async () => {
    const page = pdfPage({ items: ['text'] });
    page.getTextContent.mockRejectedValue(new Error('boom'));
    resolvePdf([page]);

    render(<PdfPreview blob={PDF} title="The report" />);

    expect(
      await screen.findByText("Couldn't render this page."),
    ).toBeInTheDocument();
  });

  it('cancels a page render and destroys the document on unmount', async () => {
    const page = pdfPage({ items: ['text'] });
    const cancel = vi.fn();
    page.render.mockReturnValue({ promise: Promise.resolve(), cancel });
    const { task } = resolvePdf([page]);
    const view = render(<PdfPreview blob={PDF} title="The report" />);

    await screen.findByRole('document', { name: 'The report PDF' });
    await waitFor(() => expect(page.render).toHaveBeenCalled());

    view.unmount();

    expect(cancel).toHaveBeenCalled();
    expect(task.destroy).toHaveBeenCalled();
  });
});
