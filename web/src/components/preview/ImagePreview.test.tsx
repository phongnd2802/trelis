import { render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import ImagePreview from './ImagePreview';

let urlCount = 0;
const createObjectURL = vi.fn<(blob: Blob) => string>(
  () => `blob:image-${(urlCount += 1)}`,
);
const revokeObjectURL = vi.fn();

beforeEach(() => {
  urlCount = 0;
  createObjectURL.mockClear();
  revokeObjectURL.mockClear();
  Object.defineProperty(URL, 'createObjectURL', {
    configurable: true,
    value: createObjectURL,
  });
  Object.defineProperty(URL, 'revokeObjectURL', {
    configurable: true,
    value: revokeObjectURL,
  });
});

describe('ImagePreview', () => {
  it('renders a PNG from one blob URL pinned to image/png', async () => {
    const file = new Blob(['not really a png'], { type: 'text/html' });
    render(<ImagePreview blob={file} fileType="png" title="A scan" />);

    const image = await screen.findByRole('img', { name: 'A scan' });
    expect(image).toHaveAttribute('src', 'blob:image-1');
    expect(image).toHaveClass('h-auto', 'max-w-full', 'object-contain');
    const typed = createObjectURL.mock.calls[0][0] as Blob;
    expect(typed.type).toBe('image/png');
    expect(createObjectURL).toHaveBeenCalledTimes(1);
  });

  it('pins a JPEG to image/jpeg, never the server Content-Type', async () => {
    const file = new Blob(['not really a jpeg'], {
      type: 'application/octet-stream',
    });
    render(<ImagePreview blob={file} fileType="JPG" title="A photo" />);

    await screen.findByRole('img', { name: 'A photo' });
    const typed = createObjectURL.mock.calls[0][0] as Blob;
    expect(typed.type).toBe('image/jpeg');
  });

  it('revokes its object URL on unmount', async () => {
    const view = render(
      <ImagePreview
        blob={new Blob(['one'])}
        fileType="jpeg"
        title="A photo"
      />,
    );

    await screen.findByRole('img', { name: 'A photo' });
    const url = createObjectURL.mock.results[0].value as string;
    view.unmount();
    expect(revokeObjectURL).toHaveBeenCalledWith(url);
  });

  it('revokes the old URL and makes one new one when the blob changes', async () => {
    const view = render(
      <ImagePreview
        blob={new Blob(['one'])}
        fileType="png"
        title="A scan"
      />,
    );

    await screen.findByRole('img', { name: 'A scan' });
    const firstUrl = createObjectURL.mock.results[0].value as string;

    view.rerender(
      <ImagePreview
        blob={new Blob(['two'])}
        fileType="png"
        title="A scan"
      />,
    );

    await waitFor(() => expect(createObjectURL).toHaveBeenCalledTimes(2));
    expect(revokeObjectURL).toHaveBeenCalledWith(firstUrl);
    expect(await screen.findByRole('img', { name: 'A scan' })).toHaveAttribute(
      'src',
      createObjectURL.mock.results[1].value,
    );
  });
});
