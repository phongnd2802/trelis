import { renderAsync } from 'docx-preview';
import { useEffect, useRef, useState } from 'react';

const ALLOWED_LINK_PROTOCOLS = new Set(['http:', 'https:', 'mailto:']);

/**
 * rewriteLinks keeps only links that lead to an allowed protocol, so a
 * document relationship can never run javascript: or open a data: page in
 * this origin, and opens the allowed ones in a new tab without a handle back.
 */
function rewriteLinks(root: ParentNode): void {
  for (const link of root.querySelectorAll<HTMLAnchorElement>('a[href]')) {
    const href = link.getAttribute('href') ?? '';
    let url: URL;
    try {
      url = new URL(href, window.location.href);
    } catch {
      link.removeAttribute('href');
      link.removeAttribute('target');
      continue;
    }

    if (!ALLOWED_LINK_PROTOCOLS.has(url.protocol)) {
      link.removeAttribute('href');
      link.removeAttribute('target');
      continue;
    }

    link.setAttribute('target', '_blank');
    link.setAttribute('rel', 'noopener noreferrer');
  }
}

interface DocxPreviewProps {
  blob: Blob;
}

/**
 * DocxPreview renders a DOCX Source File into a Shadow DOM with docx-preview,
 * which builds the DOM and its styles itself, and shows only safe links. The
 * shadow root keeps the document's generated styles away from the app.
 */
export default function DocxPreview({ blob }: DocxPreviewProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const [error, setError] = useState('');

  useEffect(() => {
    const container = containerRef.current;
    if (!container) return;
    const shadow =
      container.shadowRoot ?? container.attachShadow({ mode: 'open' });
    shadow.replaceChildren();
    const styles = document.createElement('div');
    styles.setAttribute('data-docx-styles', 'true');
    const body = document.createElement('div');
    shadow.append(styles, body);
    let cancelled = false;
    setError('');

    renderAsync(blob, body, styles, {
      inWrapper: true,
      ignoreWidth: false,
    }).then(
      () => {
        if (cancelled) return;
        for (const wrapper of shadow.querySelectorAll<HTMLElement>(
          '.docx-wrapper',
        )) {
          // docx-preview centers a fixed-width page in a column flex wrapper;
          // in a narrow sheet that puts its left edge out of reach, so
          // left-align it.
          wrapper.style.alignItems = 'flex-start';
        }
        for (const page of shadow.querySelectorAll<HTMLElement>(
          '.docx-wrapper > section',
        )) {
          // The page's auto margins center it too; drop them for the same
          // reason.
          page.style.marginLeft = '0';
          page.style.marginRight = '0';
        }
        rewriteLinks(shadow);
      },
      () => {
        if (!cancelled) setError('Could not render this document.');
      },
    );

    return () => {
      cancelled = true;
      shadow.replaceChildren();
    };
  }, [blob]);

  return (
    <div>
      <div ref={containerRef} data-slot="docx-preview" />
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
    </div>
  );
}
