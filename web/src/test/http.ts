import { vi } from 'vitest';

function headers(contentType: string): Headers {
  return {
    get: (name: string) => (name.toLowerCase() === 'content-type' ? contentType : null),
  } as Headers;
}

/** Builds a JSON response-like object for a fetch mock. */
export function jsonResponse(body: unknown, status = 200): Response {
  const text = JSON.stringify(body);
  return {
    ok: status >= 200 && status < 300,
    status,
    headers: headers('application/json'),
    text: async () => text,
    json: async () => body,
  } as unknown as Response;
}

/** Builds a binary response-like object for a fetch mock. */
export function blobResponse(body: Blob): Response {
  return {
    ok: true,
    status: 200,
    headers: headers('application/octet-stream'),
    blob: async () => body,
    text: async () => '',
  } as unknown as Response;
}

/** Builds a text response-like object for a fetch mock. */
export function textResponse(body: string, contentType = 'text/markdown'): Response {
  return {
    ok: true,
    status: 200,
    headers: headers(contentType),
    text: async () => body,
  } as unknown as Response;
}

/** ControlledStream is an SSE response whose frames the test sends. */
export interface ControlledStream {
  response: Response;
  send(text: string): void;
  close(): void;
}

/** Returns a controlled text/event-stream response. */
export function sseResponse(): ControlledStream {
  const encoder = new TextEncoder();
  let controller: ReadableStreamDefaultController<Uint8Array>;
  const body = new ReadableStream<Uint8Array>({
    start(c) {
      controller = c;
    },
  });
  return {
    response: {
      ok: true,
      status: 200,
      headers: headers('text/event-stream'),
      body,
      text: async () => '',
    } as unknown as Response,
    send(text: string) {
      controller.enqueue(encoder.encode(text));
    },
    close() {
      controller.close();
    },
  };
}

/** Encodes one Server-Sent Event frame. */
export function sseFrame(event: string, data: unknown, id = 1): string {
  return `id: ${id}\nevent: ${event}\ndata: ${JSON.stringify(data)}\n\n`;
}

/** Installs a vitest mock as the global fetch and returns it. */
export function stubFetch() {
  const mock = vi.fn();
  vi.stubGlobal('fetch', mock);
  return mock;
}

/** Returns a promise and the resolve function a test settles it with. */
export function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((settle) => {
    resolve = settle;
  });
  return { promise, resolve };
}
