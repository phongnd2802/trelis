import { vi } from 'vitest';

/** PdfPageFixture describes one page a mocked pdf.js document returns. */
export interface PdfPageFixture {
  width?: number;
  height?: number;
  items?: string[];
}

/** getDocument is the pdf.js entry point every PDF test replaces. */
export const getDocument = vi.fn();

/** GlobalWorkerOptions is pdf.js's worker configuration. */
export const GlobalWorkerOptions = { workerSrc: '' };

/** TextLayer stands in for pdf.js's text layer in jsdom. */
export class TextLayer {
  readonly textDivs: HTMLElement[] = [];

  constructor({
    container,
    textContentSource,
  }: {
    container: HTMLElement;
    textContentSource: { items: { str?: string }[] };
  }) {
    for (const item of textContentSource.items) {
      if (item.str === undefined) continue;
      const span = document.createElement('span');
      span.textContent = item.str;
      container.append(span);
      this.textDivs.push(span);
    }
  }

  async render(): Promise<void> {
    return undefined;
  }

  cancel(): void {}
}

class IntersectionObserverStub {
  constructor(private readonly callback: IntersectionObserverCallback) {}

  observe(target: Element): void {
    this.callback(
      [{ isIntersecting: true, target } as IntersectionObserverEntry],
      this as unknown as IntersectionObserver,
    );
  }

  unobserve(): void {}
  disconnect(): void {}
  takeRecords(): IntersectionObserverEntry[] {
    return [];
  }
}

/** installPdfTestStubs makes jsdom report pages in view and provides a canvas context. */
export function installPdfTestStubs(): void {
  vi.stubGlobal('IntersectionObserver', IntersectionObserverStub);
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockImplementation(
    () => ({}) as unknown as CanvasRenderingContext2D,
  );
}

/** pdfPage builds one mocked pdf.js page. */
export function pdfPage(fixture: PdfPageFixture = {}) {
  const width = fixture.width ?? 612;
  const height = fixture.height ?? 792;
  const items = fixture.items ?? [];
  return {
    getViewport: vi.fn(({ scale }: { scale: number }) => ({
      width: width * scale,
      height: height * scale,
      scale,
      rotation: 0,
      viewBox: [0, 0, width, height],
      transform: [scale, 0, 0, -scale, 0, height * scale],
      rawDims: {
        pageWidth: width,
        pageHeight: height,
        pageX: 0,
        pageY: 0,
      },
    })),
    getTextContent: vi.fn(async () => ({
      items: items.map((str) => ({ str })),
      styles: {},
    })),
    render: vi.fn(() => ({
      promise: Promise.resolve(),
      cancel: vi.fn(),
    })),
  };
}

/** pdfDocument builds a mocked pdf.js document over pages. */
export function pdfDocument(pages: ReturnType<typeof pdfPage>[]) {
  return {
    numPages: pages.length,
    getPage: vi.fn(async (pageNumber: number) => pages[pageNumber - 1]),
    destroy: vi.fn(async () => {}),
  };
}

/**
 * resolvePdf makes getDocument answer with a document over pages and returns
 * it with the loading task a test can check was destroyed.
 */
export function resolvePdf(pages: ReturnType<typeof pdfPage>[]) {
  const document = pdfDocument(pages);
  const task = {
    promise: Promise.resolve(document),
    destroy: vi.fn(async () => {}),
  };
  getDocument.mockReturnValue(task);
  return { document, task };
}
