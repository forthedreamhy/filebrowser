export const epubLimitMB = 100;

// Content-Length can be absent or describe a compressed HTTP response. Check
// the decoded stream before arrayBuffer allocates the full document.
export async function readPreviewBody(
  response: Response,
  signal: AbortSignal,
  checkSize: (bytes: number) => void
) {
  checkSize(Number(response.headers.get("Content-Length")));
  if (response.body && typeof TransformStream !== "undefined") {
    let bytes = 0;
    const counter = new TransformStream<Uint8Array, Uint8Array>({
      transform(chunk, stream) {
        bytes += chunk.byteLength;
        checkSize(bytes);
        stream.enqueue(chunk);
      },
    });
    response = new Response(response.body.pipeThrough(counter, { signal }));
  }
  const buffer = await response.arrayBuffer();
  checkSize(buffer.byteLength);
  return buffer;
}
