import { useEffect, useRef, useState } from 'react';
import {
  TextLayer,
  type PDFDocumentProxy,
  type PDFPageProxy,
} from 'pdfjs-dist';

import {
  layoutBoxToViewport,
  type PageItemRange,
} from '../../pdfHighlight';
import type { LayoutEntry } from '../../types';

/** PdfSize is one page's unscaled viewport size in PDF points. */
export interface PdfSize {
  width: number;
  height: number;
}

interface PdfPageProps {
  pdf: PDFDocumentProxy;
  pageNumber: number;
  scale: number;
  layoutBoxes: LayoutEntry[];
  textRange?: PageItemRange;
  onSize: (pageNumber: number, size: PdfSize) => void;
}

/**
 * PdfPage renders one page's canvas, text layer and highlight overlays. A
 * layout box goes through the page viewport, so rotation and a non-zero view
 * origin are honoured. A text match marks only the matched characters of its
 * first and last items, and whole items in between. A page that fails to load
 * or render says so in its placeholder instead of staying blank.
 */
export default function PdfPage({
  pdf,
  pageNumber,
  scale,
  layoutBoxes,
  textRange,
  onSize,
}: PdfPageProps) {
  const [page, setPage] = useState<PDFPageProxy | null>(null);
  const [pageError, setPageError] = useState('');
  const [renderError, setRenderError] = useState('');
  const [textError, setTextError] = useState('');
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const textLayerRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    let cancelled = false;
    setPage(null);
    setPageError('');
    setRenderError('');
    setTextError('');
    pdf.getPage(pageNumber).then(
      (loaded) => {
        if (cancelled) return;
        const viewport = loaded.getViewport({ scale: 1 });
        onSize(pageNumber, {
          width: viewport.width,
          height: viewport.height,
        });
        setPage(loaded);
      },
      () => {
        if (!cancelled) setPageError("Couldn't render this page.");
      },
    );
    return () => {
      cancelled = true;
    };
  }, [onSize, pdf, pageNumber]);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!page || !canvas) return;
    let cancelled = false;
    setRenderError('');
    const viewport = page.getViewport({ scale });
    const ratio = window.devicePixelRatio || 1;
    canvas.width = Math.floor(viewport.width * ratio);
    canvas.height = Math.floor(viewport.height * ratio);
    canvas.style.width = `${viewport.width}px`;
    canvas.style.height = `${viewport.height}px`;
    const context = canvas.getContext('2d');
    if (!context) return;
    const task = page.render({
      canvas,
      viewport,
      transform: ratio === 1 ? undefined : [ratio, 0, 0, ratio, 0, 0],
    });
    task.promise.catch((reason: unknown) => {
      if (!cancelled && !isRenderingCancelled(reason)) {
        setRenderError("Couldn't render this page.");
      }
    });
    return () => {
      cancelled = true;
      task.cancel();
    };
  }, [page, scale]);

  useEffect(() => {
    const container = textLayerRef.current;
    if (!page || !container) return;
    let cancelled = false;
    let layer: TextLayer | null = null;
    const viewport = page.getViewport({ scale });
    setTextError('');
    container.replaceChildren();
    container.style.setProperty('--total-scale-factor', String(viewport.scale));
    container.style.setProperty('--scale-round-x', '1px');
    container.style.setProperty('--scale-round-y', '1px');

    page
      .getTextContent()
      .then((content) => {
        if (cancelled) return;
        layer = new TextLayer({
          textContentSource: content,
          container,
          viewport,
        });
        return layer.render().then(() => {
          if (cancelled || !layer) return;
          markRange(layer.textDivs, textRange);
        });
      })
      .catch((reason: unknown) => {
        if (!cancelled && !isRenderingCancelled(reason)) {
          setTextError("Couldn't render this page.");
        }
      });

    return () => {
      cancelled = true;
      layer?.cancel();
      container.replaceChildren();
    };
  }, [page, scale, textRange]);

  const viewport = page?.getViewport({ scale }) ?? null;
  const error = pageError || renderError || textError;

  return (
    <>
      <canvas ref={canvasRef} aria-hidden="true" />
      <div ref={textLayerRef} className="pdf-text-layer" />
      {viewport
        ? layoutBoxes.map((entry, index) => {
            const box = layoutBoxToViewport(entry.bbox, viewport);
            return (
              <mark
                key={`${entry.start}:${entry.end}:${index}`}
                role="img"
                data-pdf-highlight="box"
                aria-label="Cited Chunk"
                className="pdf-highlight-box"
                style={{
                  left: box.left,
                  top: box.top,
                  width: box.width,
                  height: box.height,
                }}
              />
            );
          })
        : null}
      {error ? (
        <p
          role="alert"
          className="absolute inset-0 flex items-center justify-center bg-white/90 p-4 text-center text-sm text-destructive"
        >
          {error}
        </p>
      ) : null}
    </>
  );
}

/** markRange marks the characters a match covers across a page's items. */
function markRange(divs: HTMLElement[], range?: PageItemRange): void {
  if (!range) return;
  const first = Math.min(range.firstItem, range.lastItem);
  const last = Math.max(range.firstItem, range.lastItem);
  for (let index = first; index <= last; index += 1) {
    const div = divs[index];
    if (!div) continue;
    if (index > first && index < last) {
      markWhole(div);
      continue;
    }
    markPart(
      div,
      index === first ? range.firstChar : 0,
      index === last ? range.lastChar : (div.textContent?.length ?? 0),
    );
  }
}

/** markPart marks the [start, end) characters of one text-layer span. */
function markPart(div: HTMLElement, start: number, end: number): void {
  const text = div.textContent ?? '';
  const from = Math.max(0, Math.min(start, text.length));
  const to = Math.max(0, Math.min(end, text.length));
  if (to <= from) return;
  if (from === 0 && to === text.length) {
    markWhole(div);
    return;
  }
  const node = div.firstChild;
  if (!(node instanceof Text)) {
    markWhole(div);
    return;
  }
  const range = document.createRange();
  range.setStart(node, Math.min(from, node.length));
  range.setEnd(node, Math.min(to, node.length));
  const mark = document.createElement('mark');
  mark.className = 'pdf-text-highlight';
  mark.dataset.pdfHighlight = 'text';
  mark.title = 'Cited Chunk';
  range.surroundContents(mark);
}

/** markWhole marks a whole text-layer span. */
function markWhole(div: HTMLElement): void {
  div.classList.add('pdf-text-highlight');
  div.dataset.pdfHighlight = 'text';
  div.title = 'Cited Chunk';
}

/** isRenderingCancelled reports whether pdf.js stopped a render on purpose. */
function isRenderingCancelled(reason: unknown): boolean {
  return (
    typeof reason === 'object' &&
    reason !== null &&
    'name' in reason &&
    (reason as { name?: unknown }).name === 'RenderingCancelledException'
  );
}
