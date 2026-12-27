// Limit the compressed data in each decoder call, since even one call can
// produce multiple output chunks before stream backpressure takes effect.
const inputChunkSize = 8 * 1024;

export async function checkExpandedBytes(
  bytes: Uint8Array,
  format: "gzip" | "deflate-raw",
  limit: number,
  signal?: AbortSignal
): Promise<boolean> {
  if (signal?.aborted) throw signal.reason;
  if (!Number.isSafeInteger(limit) || limit < 0) return false;

  let decoder: DecompressionStream;
  try {
    decoder = new DecompressionStream(format);
  } catch {
    // Older browsers may have gzip but not deflate-raw. The caller has
    // already checked the declared sizes in the archive metadata.
    return true;
  }

  let offset = 0;
  const source = new ReadableStream<BufferSource>({
    pull(controller) {
      const chunk = bytes.slice(offset, offset + inputChunkSize);
      if (!chunk.byteLength) return controller.close();
      offset += chunk.byteLength;
      controller.enqueue(chunk);
    },
  });

  let total = 0;
  const counter = new WritableStream<Uint8Array>({
    write(chunk) {
      total += chunk.byteLength;
      if (total > limit) throw new RangeError("Preview limit exceeded");
    },
  });
  try {
    await source.pipeThrough(decoder, { signal }).pipeTo(counter, { signal });
    return format === "gzip" || total === limit;
  } catch {
    if (signal?.aborted) throw signal.reason;
    return false;
  }
}
