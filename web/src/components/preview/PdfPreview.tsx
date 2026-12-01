import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  GlobalWorkerOptions,
  getDocument,
  type PDFDocumentProxy,
} from 'pdfjs-dist';
import workerUrl from 'pdfjs-dist/build/pdf.worker.min.mjs?url';

import {
  matchChunkInText,
  type LayoutPageBoxes,
  type PageItemRange,
  type PageTextItems,
} from '../../pdfHighlight';
import { LoadingSkeleton } from '../ui/loading-skeleton';
import PdfPage, { type PdfSize } from './PdfPage';

GlobalWorkerOptions.workerSrc = workerUrl;

/** PdfHighlight asks the view to mark one cited Chunk. */
export type PdfHighlight =
  | { kind: 'layout'; pages: LayoutPageBoxes[] }
  | { kind: 'text'; content: string; pages?: number[] | null };

interface PdfPreviewProps {
  blob: Blob;
  title: string;
  highlight?: PdfHighlight;
  /** onHighlight reports whether the Chunk could be placed on a page. */
  onHighlight?: (outcome: 'placed' | 'not-found') => void;
}

interface LoadedPdf {
  document: PDFDocumentProxy;
  blobVersion: number;
}

interface TextResult {
  pdf: PDFDocumentProxy;
  key: string;
  pages: PageItemRange[] | null;
}

/**
 * PdfPreview renders a PDF with pdf.js: one page per block, scaled to the
 * sheet's width, with a selectable text layer. Only pages near the viewport
 * are rendered, and a page's render is cancelled once it scrolls far away.
 * With a highlight it scrolls to the first highlighted page and draws the
 * Docling boxes or marks the matched text-layer characters, searching the
 * Chunk's pages first and the rest of the PDF a page at a time. One outcome
 * is reported per blob and highlight once the PDF is loaded. The worker is
 * served from the app bundle, and pdf.js runs with scripting off.
 */
export default function PdfPreview({
  blob,
  title,
  highlight,
  onHighlight,
}: PdfPreviewProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const pageRefs = useRef(new Map<number, HTMLDivElement>());
  const onHighlightRef = useRef(onHighlight);
  const reportedRef = useRef<string | null>(null);
  const blobRef = useRef(blob);
  const blobVersionRef = useRef(0);
  if (blobRef.current !== blob) {
    blobRef.current = blob;
    blobVersionRef.current += 1;
  }
  const blobVersion = blobVersionRef.current;

  const [loaded, setLoaded] = useState<LoadedPdf | null>(null);
  const [loadFailure, setLoadFailure] = useState<{
    blobVersion: number;
  } | null>(null);
  const [textResult, setTextResult] = useState<TextResult | null>(null);
  const [baseSize, setBaseSize] = useState<PdfSize | null>(null);
  const [pageSizes, setPageSizes] = useState<Map<number, PdfSize>>(
    () => new Map(),
  );
  const [width, setWidth] = useState(0);
  const [activePages, setActivePages] = useState<Set<number>>(new Set());
  const textContent = highlight?.kind === 'text' ? highlight.content : null;
  const pagesKey =
    highlight?.kind === 'text' ? (highlight.pages?.join(',') ?? '') : '';
  const textKey = `${pagesKey}:${textContent ?? ''}`;
  const knownPages = useMemo(
    () =>
      pagesKey === ''
        ? []
        : pagesKey
            .split(',')
            .map(Number)
            .filter((page) => Number.isInteger(page) && page >= 1),
    [pagesKey],
  );
  const loadFailed = loadFailure?.blobVersion === blobVersion;
  const error = loadFailed ? 'Could not open this PDF.' : '';

  const rememberPageSize = useCallback(
    (pageNumber: number, size: PdfSize) => {
      setPageSizes((current) => {
        const known = current.get(pageNumber);
        if (known?.width === size.width && known?.height === size.height) {
          return current;
        }
        const next = new Map(current);
        next.set(pageNumber, size);
        return next;
      });
    },
    [],
  );

  useEffect(() => {
    onHighlightRef.current = onHighlight;
  }, [onHighlight]);

  useEffect(() => {
    const element = containerRef.current;
    if (!element) return;
    const update = () => setWidth(element.clientWidth);
    update();
    const observer = new ResizeObserver(update);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  useEffect(() => {
    const version = blobVersionRef.current;
    let cancelled = false;
    let task: ReturnType<typeof getDocument> | null = null;
    setLoaded(null);
    setLoadFailure(null);
    setTextResult(null);
    setBaseSize(null);
    setPageSizes(new Map());
    setActivePages(new Set());

    (async () => {
      try {
        const data = new Uint8Array(await blob.arrayBuffer());
        if (cancelled) return;
        // pdfjs-dist 6 removed isEvalSupported together with eval itself:
        // the build contains no eval, so opening a PDF cannot execute script.
        task = getDocument({ data });
        const document = await task.promise;
        if (cancelled) return;
        const first = await document.getPage(1);
        if (cancelled) return;
        const viewport = first.getViewport({ scale: 1 });
        setBaseSize({ width: viewport.width, height: viewport.height });
        setLoaded({ document, blobVersion: version });
      } catch {
        if (!cancelled) setLoadFailure({ blobVersion: version });
      }
    })();

    return () => {
      cancelled = true;
      if (task) void task.destroy();
    };
  }, [blob]);

  useEffect(() => {
    if (!loaded) return;
    const elements = [...pageRefs.current.values()];
    if (elements.length === 0) return;
    const observer = new IntersectionObserver(
      (entries) => {
        setActivePages((current) => {
          const next = new Set(current);
          for (const entry of entries) {
            const pageNumber = Number(
              (entry.target as HTMLElement).dataset.pdfPage,
            );
            if (!Number.isFinite(pageNumber)) continue;
            if (entry.isIntersecting) next.add(pageNumber);
            else next.delete(pageNumber);
          }
          return next;
        });
      },
      { rootMargin: '800px 0px' },
    );
    for (const element of elements) observer.observe(element);
    return () => observer.disconnect();
  }, [baseSize, loaded]);

  useEffect(() => {
    if (!loaded || textContent === null) {
      setTextResult(null);
      return;
    }
    let cancelled = false;
    const document = loaded.document;
    setTextResult(null);

    (async () => {
      const cache = new Map<number, PageTextItems>();
      const read = async (
        pageNumber: number,
      ): Promise<PageTextItems | null> => {
        if (pageNumber < 1 || pageNumber > document.numPages) return null;
        const cached = cache.get(pageNumber);
        if (cached) return cached;
        const page = await document.getPage(pageNumber);
        const content = await page.getTextContent();
        const result: PageTextItems = {
          page: pageNumber,
          items: content.items
            .filter(
              (item) => 'str' in item && typeof item.str === 'string',
            )
            .map((item) => ({ str: (item as { str: string }).str })),
        };
        cache.set(pageNumber, result);
        return result;
      };

      if (knownPages.length > 0) {
        const priority: PageTextItems[] = [];
        for (const pageNumber of knownPages) {
          if (cancelled) return;
          const page = await read(pageNumber);
          if (cancelled) return;
          if (page) priority.push(page);
          await yieldToMain();
        }
        if (cancelled) return;
        const match = matchChunkInText(textContent, priority);
        if (match) {
          setTextResult({ pdf: document, key: textKey, pages: match });
          return;
        }
      }

      let previous: PageTextItems | null = null;
      for (
        let pageNumber = 1;
        pageNumber <= document.numPages;
        pageNumber += 1
      ) {
        if (cancelled) return;
        const page = await read(pageNumber);
        if (cancelled) return;
        if (!page) continue;
        const match = matchChunkInText(
          textContent,
          previous ? [previous, page] : [page],
        );
        if (match) {
          setTextResult({ pdf: document, key: textKey, pages: match });
          return;
        }
        previous = page;
        await yieldToMain();
      }
      if (!cancelled) setTextResult({ pdf: document, key: textKey, pages: null });
    })().catch(() => {
      if (!cancelled) setTextResult({ pdf: document, key: textKey, pages: null });
    });

    return () => {
      cancelled = true;
    };
  }, [knownPages, loaded, textContent, textKey]);

  const highlightKey = useMemo(() => {
    if (!highlight) return '';
    if (highlight.kind === 'text') {
      return `text:${highlight.pages?.join(',') ?? ''}:${highlight.content}`;
    }
    return `layout:${highlight.pages
      .map(
        (page) =>
          `${page.page}:${page.boxes
            .map((box) => `${box.start}-${box.end}`)
            .join('.')}`,
      )
      .join(',')}`;
  }, [highlight]);

  const reportOutcome = useMemo<'placed' | 'not-found' | null>(() => {
    if (!highlight) return null;
    if (loadFailed) return 'not-found';
    if (!loaded || loaded.blobVersion !== blobVersion) return null;
    if (highlight.kind === 'layout') {
      if (highlight.pages.length === 0) return 'not-found';
      const page = highlight.pages[0].page;
      return page >= 1 && page <= loaded.document.numPages
        ? 'placed'
        : 'not-found';
    }
    if (
      !textResult ||
      textResult.pdf !== loaded.document ||
      textResult.key !== textKey
    ) {
      return null;
    }
    if (!textResult.pages || textResult.pages.length === 0) {
      return 'not-found';
    }
    const page = textResult.pages[0].page;
    return page >= 1 && page <= loaded.document.numPages
      ? 'placed'
      : 'not-found';
  }, [blobVersion, highlight, loadFailed, loaded, textKey, textResult]);

  useEffect(() => {
    if (reportOutcome === null) return;
    const key = `${blobVersion}:${highlightKey}`;
    if (reportedRef.current === key) return;
    reportedRef.current = key;
    onHighlightRef.current?.(reportOutcome);
  }, [blobVersion, highlightKey, reportOutcome]);

  const document = loaded?.document ?? null;
  const scale = baseSize ? (width > 0 ? width / baseSize.width : 1) : 0;
  const targetPage =
    highlight?.kind === 'layout'
      ? highlight.pages[0]?.page
      : textResult && document && textResult.pdf === document
        ? textResult.pages?.[0]?.page
        : undefined;

  useEffect(() => {
    if (!document || targetPage === undefined) return;
    const page = pageRefs.current.get(targetPage);
    if (!page) return;
    const frame = requestAnimationFrame(() => {
      page.scrollIntoView?.({ block: 'start' });
    });
    return () => cancelAnimationFrame(frame);
  }, [baseSize, document, targetPage]);

  const pageNumbers = document
    ? Array.from({ length: document.numPages }, (_, index) => index + 1)
    : [];

  return (
    <div
      ref={containerRef}
      role="document"
      aria-label={`${title} PDF`}
      className="space-y-4"
    >
      {error ? (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      ) : null}
      {!document && !error ? (
        <LoadingSkeleton label="Loading PDF…" lines={['h-64 w-full']} />
      ) : null}
      {document && baseSize
        ? pageNumbers.map((pageNumber) => {
            const boxes =
              highlight?.kind === 'layout'
                ? (highlight.pages.find((page) => page.page === pageNumber)
                    ?.boxes ?? [])
                : [];
            const range = textResult?.pages?.find(
              (match) => match.page === pageNumber,
            );
            const size = pageSizes.get(pageNumber) ?? baseSize;
            return (
              <div
                key={pageNumber}
                ref={(element) => {
                  if (element) pageRefs.current.set(pageNumber, element);
                  else pageRefs.current.delete(pageNumber);
                }}
                data-pdf-page={pageNumber}
                role="group"
                aria-label={`Page ${pageNumber}`}
                className="relative mx-auto w-full overflow-hidden rounded-sm bg-white shadow-sm"
                style={{
                  aspectRatio: `${size.width} / ${size.height}`,
                }}
              >
                {activePages.has(pageNumber) ? (
                  <PdfPage
                    pdf={document}
                    pageNumber={pageNumber}
                    scale={scale}
                    layoutBoxes={boxes}
                    textRange={range}
                    onSize={rememberPageSize}
                  />
                ) : null}
              </div>
            );
          })
        : null}
    </div>
  );
}

/** yieldToMain lets the browser paint between text-extraction pages. */
function yieldToMain(): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, 0));
}
