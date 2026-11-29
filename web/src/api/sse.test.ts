import { describe, expect, it } from 'vitest';

import { SSEParser } from './sse';

describe('SSEParser', () => {
  it('parses a frame split across two chunks', () => {
    const parser = new SSEParser();

    expect(parser.feed('id: 7\nevent: tok')).toEqual([]);
    expect(parser.feed('en\ndata: {"text":"Hi"}\n\n')).toEqual([
      { id: '7', event: 'token', data: '{"text":"Hi"}' },
    ]);
  });

  it('parses two frames in one chunk', () => {
    const parser = new SSEParser();

    expect(
      parser.feed('event: one\ndata: 1\n\nevent: two\ndata: 2\n\n'),
    ).toEqual([
      { event: 'one', data: '1' },
      { event: 'two', data: '2' },
    ]);
  });

  it('handles CRLF endings, including a split between the two bytes', () => {
    const parser = new SSEParser();

    expect(parser.feed('event: token\r')).toEqual([]);
    expect(parser.feed('\ndata: hi\r\n\r\n')).toEqual([{ event: 'token', data: 'hi' }]);
  });

  it('skips comment frames', () => {
    const parser = new SSEParser();

    expect(parser.feed(': keepalive\n\nevent: token\ndata: hi\n\n')).toEqual([
      { event: 'token', data: 'hi' },
    ]);
  });

  it('joins multi-line data with a newline', () => {
    const parser = new SSEParser();

    expect(parser.feed('data: line one\ndata: line two\n\n')).toEqual([
      { data: 'line one\nline two' },
    ]);
  });

  it('keeps an id and event name on the frame', () => {
    const parser = new SSEParser();

    expect(parser.feed('id: 12\nevent: citation\ndata: {"marker":1}\n\n')).toEqual([
      { id: '12', event: 'citation', data: '{"marker":1}' },
    ]);
  });

  it('flushes an unterminated frame at the end of a stream', () => {
    const parser = new SSEParser();

    parser.feed('event: token\ndata: hi');

    expect(parser.flush()).toEqual([{ event: 'token', data: 'hi' }]);
  });
});
