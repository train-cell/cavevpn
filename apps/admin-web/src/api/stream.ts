/** One message of the gateway's event stream. */
export interface StreamEvent {
  id: string;
  event: string;
  data: string;
}

/**
 * Reads an event stream. The browser's own EventSource cannot send headers, and
 * the gateway wants the request token with every request.
 */
export async function* events(body: ReadableStream<Uint8Array>): AsyncGenerator<StreamEvent | null> {
  const reader = body.getReader();
  const text = new TextDecoder();
  let rest = "";
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) return;
      rest += text.decode(value, { stream: true });
      const parts = rest.split("\n\n");
      rest = parts.pop()!;
      for (const part of parts) {
        const e: StreamEvent = { id: "", event: "", data: "" };
        for (const line of part.split("\n")) {
          const at = line.indexOf(": ");
          const name = line.slice(0, at);
          if (name === "id" || name === "event" || name === "data") e[name] = line.slice(at + 2);
        }
        // A comment only says that the line is still there.
        yield e.event ? e : null;
      }
    }
  } finally {
    void reader.cancel().catch(() => undefined);
  }
}
