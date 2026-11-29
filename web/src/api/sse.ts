/** SSEEvent is one parsed Server-Sent Event frame. */
export interface SSEEvent {
  id?: string;
  event?: string;
  data: string;
}

/**
 * SSEParser turns a text stream into Server-Sent Events. It keeps partial
 * lines and frames between feeds, accepts \n, \r\n and \r endings, skips
 * comments, and joins multi-line data with a newline.
 */
export class SSEParser {
  private buffer = '';
  private dataLines: string[] = [];
  private eventName: string | undefined;
  private eventId: string | undefined;

  /** Feeds decoded text and returns the events it completes. */
  feed(text: string): SSEEvent[] {
    this.buffer += text;
    const events: SSEEvent[] = [];
    let lineStart = 0;
    let i = 0;

    while (i < this.buffer.length) {
      const char = this.buffer[i];
      if (char === '\n') {
        this.consumeLine(this.buffer.slice(lineStart, i), events);
        i += 1;
        lineStart = i;
      } else if (char === '\r') {
        // A trailing \r may be the first half of \r\n in the next chunk.
        if (i + 1 === this.buffer.length) break;
        this.consumeLine(this.buffer.slice(lineStart, i), events);
        i += this.buffer[i + 1] === '\n' ? 2 : 1;
        lineStart = i;
      } else {
        i += 1;
      }
    }

    this.buffer = this.buffer.slice(lineStart);
    return events;
  }

  /** Dispatches the final unterminated frame at the end of the stream. */
  flush(): SSEEvent[] {
    const events: SSEEvent[] = [];
    if (this.buffer.length > 0) {
      const line = this.buffer.endsWith('\r') ? this.buffer.slice(0, -1) : this.buffer;
      this.consumeLine(line, events);
      this.buffer = '';
    }
    this.dispatch(events);
    return events;
  }

  private consumeLine(line: string, events: SSEEvent[]) {
    if (line === '') {
      this.dispatch(events);
      return;
    }
    if (line.startsWith(':')) return;

    const colon = line.indexOf(':');
    let field = line;
    let value = '';
    if (colon !== -1) {
      field = line.slice(0, colon);
      value = line.slice(colon + 1);
      if (value.startsWith(' ')) value = value.slice(1);
    }

    if (field === 'data') {
      this.dataLines.push(value);
    } else if (field === 'event') {
      this.eventName = value;
    } else if (field === 'id') {
      this.eventId = value;
    }
  }

  private dispatch(events: SSEEvent[]) {
    if (this.dataLines.length > 0) {
      const event: SSEEvent = { data: this.dataLines.join('\n') };
      if (this.eventId !== undefined) event.id = this.eventId;
      if (this.eventName !== undefined) event.event = this.eventName;
      events.push(event);
    }
    this.dataLines = [];
    this.eventName = undefined;
    this.eventId = undefined;
  }
}
