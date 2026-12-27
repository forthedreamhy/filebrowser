import { deflateRawSync, gzipSync } from "node:zlib";
import { afterEach, expect, it, vi } from "vitest";
import { checkExpandedBytes } from "../decompression";

afterEach(() => vi.unstubAllGlobals());

const text = new TextEncoder().encode("中文表格\n".repeat(5000));

it.each([
  ["gzip", gzipSync(text)],
  ["deflate-raw", deflateRawSync(text)],
] as const)(
  "checks %s output while reading a compressed subarray",
  async (format, data) => {
    const limit = text.byteLength;
    expect(await checkExpandedBytes(data, format, limit)).toBe(true);
    expect(await checkExpandedBytes(data, format, limit - 1)).toBe(false);
    expect(await checkExpandedBytes(data, format, limit + 1)).toBe(
      format === "gzip"
    );
    expect(await checkExpandedBytes(data.subarray(0, -4), format, limit)).toBe(
      false
    );
  }
);

it("handles an empty entry and a zero limit", async () => {
  expect(await checkExpandedBytes(deflateRawSync(""), "deflate-raw", 0)).toBe(
    true
  );
  expect(await checkExpandedBytes(gzipSync("x"), "gzip", 0)).toBe(false);
});

it("keeps metadata-only checks when the browser lacks the decoder", async () => {
  vi.stubGlobal("DecompressionStream", undefined);
  expect(await checkExpandedBytes(gzipSync(text), "gzip", 1)).toBe(true);
  vi.stubGlobal(
    "DecompressionStream",
    class {
      constructor() {
        throw new TypeError("Unsupported compression format");
      }
    }
  );
  expect(await checkExpandedBytes(deflateRawSync(text), "deflate-raw", 1)).toBe(
    true
  );
});

it("feeds bounded input chunks and stops early when over budget", async () => {
  const bytes = new Uint8Array(256 * 1024);
  const chunks: number[] = [];
  vi.stubGlobal(
    "DecompressionStream",
    class extends TransformStream {
      constructor() {
        super({
          transform(chunk, stream) {
            chunks.push(chunk.byteLength);
            stream.enqueue(chunk);
          },
        });
      }
    }
  );
  expect(await checkExpandedBytes(bytes, "gzip", 10)).toBe(false);
  expect(chunks.length).toBeGreaterThan(0);
  expect(Math.max(...chunks)).toBeLessThanOrEqual(16 * 1024);
  expect(chunks.reduce((n, size) => n + size, 0)).toBeLessThan(bytes.length);
});

it("propagates cancellation before and during decompression", async () => {
  const controller = new AbortController();
  const { signal } = controller;
  const data = gzipSync(text);
  const pending = checkExpandedBytes(data, "gzip", text.byteLength, signal);
  controller.abort();
  await expect(pending).rejects.toBe(signal.reason);
  await expect(
    checkExpandedBytes(data, "gzip", text.byteLength, signal)
  ).rejects.toBe(signal.reason);
});
