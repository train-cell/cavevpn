import { describe, expect, it } from "vitest";
import { events, type StreamEvent } from "../../src/api/stream";

const text = 'retry: 2000\nid: ev-1.4\nevent: hello\ndata: {}\n\n: \n\nid: ev-1.5\nevent: notice\ndata: {"topic":"συσκευές"}\n\nid: ev-1.6\nevent: notice\ndata: {"to';

const read = async (...chunks: Uint8Array[]): Promise<(StreamEvent | null)[]> => {
  const out: (StreamEvent | null)[] = [];
  for await (const e of events(new ReadableStream({ start: (c) => (chunks.forEach((x) => c.enqueue(x)), c.close()) }))) out.push(e);
  return out;
};

describe("the event stream", () => {
  const raw = new TextEncoder().encode(text);
  const want = [{ id: "ev-1.4", event: "hello", data: "{}" }, null, { id: "ev-1.5", event: "notice", data: '{"topic":"συσκευές"}' }];

  it("is the same wherever the network cuts it, also inside a letter", async () => {
    for (let at = 0; at <= raw.length; at++) expect(await read(raw.slice(0, at), raw.slice(at))).toEqual(want);
    expect(await read(...Array.from(raw, (b) => Uint8Array.of(b)))).toEqual(want);
  });

  it("lets go of the line when nobody reads on", async () => {
    let released = false;
    const body = new ReadableStream<Uint8Array>({ start: (c) => c.enqueue(raw), cancel: () => void (released = true) });
    for await (const _ of events(body)) break;
    expect(released).toBe(true);
  });
});
