import { describe, expect, it, vi } from 'vitest';

import { ApiError } from './api/client';
import {
  createSourceCache,
  documentHeading,
  documentLabel,
  sourceErrorText,
} from './sources';
import { jsonResponse, stubFetch } from './test/http';

const documentInfo = {
  id: 'doc-1',
  title: 'Tax Guide',
  file_name: 'tax.md',
  file_type: 'md',
};

const chunk = {
  id: 'chunk-1',
  document_id: 'doc-1',
  seq: 3,
  content: 'The chunk text.',
  context_header: '',
  start_offset: 0,
  end_offset: 15,
};

describe('documentLabel', () => {
  it('uses the title and falls back to the file name', () => {
    expect(documentLabel(documentInfo)).toBe('Tax Guide');
    expect(documentLabel({ ...documentInfo, title: '' })).toBe('tax.md');
  });
});

describe('documentHeading', () => {
  it('adds the file name only when it differs from the title', () => {
    expect(documentHeading(documentInfo)).toBe('Tax Guide (tax.md)');
    expect(documentHeading({ ...documentInfo, title: 'tax.md' })).toBe('tax.md');
    expect(documentHeading({ ...documentInfo, title: '' })).toBe('tax.md');
  });
});

describe('sourceErrorText', () => {
  it('says a missing source is not available', () => {
    expect(sourceErrorText(new ApiError('missing', 404))).toBe('Source not available.');
  });

  it('uses the error message for another failure', () => {
    expect(sourceErrorText(new ApiError('model provider rejected the call', 502))).toBe(
      'model provider rejected the call',
    );
  });
});

describe('createSourceCache', () => {
  it('makes one Document request per id across callers', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse({ success: true, data: documentInfo }));
    const cache = createSourceCache('secret', vi.fn());

    const [first, second] = await Promise.all([
      cache.document('doc-1'),
      cache.document('doc-1'),
    ]);

    expect(first).toEqual(documentInfo);
    expect(second).toBe(first);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/documents/doc-1',
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer secret' }),
      }),
    );
  });

  it('makes one Chunk request per id across callers', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse({ success: true, data: chunk }));
    const cache = createSourceCache('secret', vi.fn());

    const [first, second] = await Promise.all([
      cache.chunk('chunk-1'),
      cache.chunk('chunk-1'),
    ]);

    expect(first).toEqual(chunk);
    expect(second).toBe(first);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it('evicts a rejected request so the next call retries it', async () => {
    const fetchMock = stubFetch();
    fetchMock
      .mockResolvedValueOnce(
        jsonResponse({ success: false, error: { code: 1000, message: 'boom' } }, 500),
      )
      .mockResolvedValueOnce(jsonResponse({ success: true, data: chunk }));
    const cache = createSourceCache('secret', vi.fn());

    await expect(cache.chunk('chunk-1')).rejects.toMatchObject({ status: 500 });
    await expect(cache.chunk('chunk-1')).resolves.toEqual(chunk);

    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it('reports a 401 to the app once across ids', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse({ error: 'invalid API key' }, 401));
    const onUnauthorized = vi.fn();
    const cache = createSourceCache('secret', onUnauthorized);

    await Promise.allSettled([cache.document('doc-1'), cache.chunk('chunk-1')]);

    expect(onUnauthorized).toHaveBeenCalledTimes(1);
  });
});
