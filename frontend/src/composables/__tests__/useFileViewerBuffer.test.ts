import { gzipSync } from "node:zlib";
import { createPinia, setActivePinia } from "pinia";
import { effectScope, nextTick } from "vue";
import { beforeEach, expect, it, onTestFinished, vi } from "vitest";

import { useFileStore } from "@/stores/file";
import { useFileViewerBuffer } from "@/composables/useFileViewerBuffer";
import { withinArchiveLimits } from "@/utils/archiveLimits";

const fetchURL = vi.hoisted(() => vi.fn());
vi.mock("@/api/utils", () => ({ fetchURL }));
vi.mock("vue-i18n", () => ({
  useI18n: () => ({
    t: (key: string, args?: { limit: number }) =>
      args ? `${key} ${args.limit}` : key,
  }),
}));

beforeEach(() => {
  setActivePinia(createPinia());
  fetchURL.mockReset();
});

function pendingBody() {
  const body = Promise.withResolvers<ArrayBuffer>();
  fetchURL.mockResolvedValueOnce({
    status: 200,
    headers: new Headers(),
    arrayBuffer: () => body.promise,
  });
  return body;
}

function openViewer(resource: Partial<Resource> = {}) {
  const store = useFileStore();
  store.req = {
    path: "/a.docx",
    name: "a.docx",
    isDir: false,
    extension: ".docx",
    size: 1,
    ...resource,
  } as Resource;
  const scope = effectScope();
  onTestFinished(() => scope.stop());
  const viewer = scope.run(useFileViewerBuffer)!;
  return { store, scope, ...viewer };
}

it("cancels superseded requests even when returning to the same file", async () => {
  const first = pendingBody();
  pendingBody();
  const last = pendingBody();
  const { store, file } = openViewer();
  await nextTick();
  store.req!.path = "/b.docx";
  await nextTick();
  store.req!.path = "/a.docx";
  await nextTick();

  const latest = new ArrayBuffer(2);
  last.resolve(latest);
  await vi.waitFor(() => expect(file.value).toBe(latest));
  first.resolve(new ArrayBuffer(1));
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(file.value).toBe(latest);
  expect(fetchURL.mock.calls.map(([, opts]) => opts.signal?.aborted)).toEqual([
    true,
    true,
    false,
  ]);
});

it("aborts pending reads on close without displaying cancellation errors", async () => {
  const body = pendingBody();
  const { scope, loadError } = openViewer();
  await nextTick();
  scope.stop();
  body.reject(new DOMException("Canceled", "AbortError"));
  await nextTick();
  expect(loadError.value).toBe("");
  expect(fetchURL.mock.calls[0][1].signal?.aborted).toBe(true);
});

it("still reports a failure for the current file", async () => {
  fetchURL.mockRejectedValueOnce(new Error("Could not fetch file"));
  const { loadError } = openViewer();
  await nextTick();
  expect(loadError.value).toBe("Could not fetch file");
});

const MB = 1024 * 1024;

// Synthetic directory records only. Parsing must not need actual payloads.
function zipMetadata(sizes: number[], zip64 = false) {
  const record = zip64 ? 58 : 46;
  const length = sizes.length * record;
  const end = 30 + length + (zip64 ? 76 : 0);
  const view = new DataView(new ArrayBuffer(end + 22));
  view.setUint32(0, 0x04034b50, true);
  sizes.forEach((size, index) => {
    const pos = 30 + index * record;
    view.setUint32(pos, 0x02014b50, true);
    view.setUint32(pos + 24, zip64 ? 0xffffffff : size, true);
    if (zip64) {
      view.setUint16(pos + 30, 12, true);
      view.setUint16(pos + 46, 1, true);
      view.setUint16(pos + 48, 8, true);
      view.setUint32(pos + 50, size, true);
    }
  });
  if (zip64) {
    const pos = 30 + length;
    view.setUint32(pos, 0x06064b50, true);
    view.setUint32(pos + 32, sizes.length, true);
    view.setUint32(pos + 40, length, true);
    view.setUint32(pos + 48, 30, true);
    view.setUint32(end - 20, 0x07064b50, true);
    view.setUint32(end - 12, pos, true);
  }
  view.setUint32(end, 0x06054b50, true);
  view.setUint16(end + 10, zip64 ? 0xffff : sizes.length, true);
  view.setUint32(end + 12, zip64 ? 0xffffffff : length, true);
  view.setUint32(end + 16, zip64 ? 0xffffffff : 30, true);
  return view.buffer;
}

it.each([true, false])(
  "checks declared ZIP sizes without expanding data (ZIP64=%s)",
  (zip64) => {
    const boundary = [100 * MB, 100 * MB, 56 * MB];
    expect(withinArchiveLimits(zipMetadata(boundary, zip64))).toBe(true);
    expect(withinArchiveLimits(zipMetadata([...boundary, 1], zip64))).toBe(
      false
    );
    expect(withinArchiveLimits(zipMetadata([100 * MB + 1], zip64))).toBe(false);
    expect(withinArchiveLimits(zipMetadata([1], zip64).slice(0, -1))).toBe(
      false
    );
  }
);

it("limits archive directory size and gzip expansion, leaving non-ZIP documents alone", () => {
  expect(withinArchiveLimits(zipMetadata(Array(10000).fill(0)))).toBe(true);
  expect(withinArchiveLimits(zipMetadata(Array(10001).fill(0)))).toBe(false);
  const gzip = new DataView(new ArrayBuffer(18));
  gzip.setUint16(0, 0x1f8b);
  gzip.setUint32(14, 256 * MB + 1, true);
  expect(withinArchiveLimits(gzip.buffer)).toBe(false);
  expect(
    withinArchiveLimits(new TextEncoder().encode("<html>文档</html>").buffer)
  ).toBe(true);
});

it("passes the original gzip stream to the viewer after checking it", async () => {
  const source = new Uint8Array(gzipSync("中文预览样例")).buffer;
  const body = pendingBody();
  const { file, loadError } = openViewer({ extension: ".gz" });
  body.resolve(source);
  await vi.waitFor(() => expect(file.value).toBe(source));
  expect(loadError.value).toBe("");
});

it("rejects a truncated gzip stream even when its declared size fits", async () => {
  const source = new Uint8Array(gzipSync("中文预览样例")).buffer;
  const truncated = source.slice(0, -1);
  new DataView(truncated).setUint32(truncated.byteLength - 4, 0, true);
  expect(withinArchiveLimits(truncated)).toBe(true);
  const body = pendingBody();
  const { file, loadError } = openViewer({ extension: ".gz" });
  body.resolve(truncated);
  await vi.waitFor(() =>
    expect(loadError.value).toBe("files.previewResourceLimit")
  );
  expect(file.value).toBeNull();
});

it.each([".docx", ".pptx", ".xlsx", ".zip"])(
  "stops %s before rendering an oversized declared directory",
  async (extension) => {
    fetchURL.mockResolvedValueOnce(new Response(zipMetadata([101 * MB])));
    const { file, loadError } = openViewer({ extension });
    await vi.waitFor(() => expect(loadError.value || file.value).toBeTruthy());
    expect(file.value).toBeNull();
    expect(loadError.value).toBe("files.previewResourceLimit");
  }
);

it("skips the raw request if the file metadata already exceeds the limit", () => {
  const { file, loadError } = openViewer({ size: 50 * MB + 1 });
  expect(fetchURL).not.toHaveBeenCalled();
  expect(file.value).toBeNull();
  expect(loadError.value).toBe("files.previewTooLarge 50");
});

it.each([
  [new Response("denied", { status: 202 }), "files.previewFailed"],
  [
    new Response("oversized", {
      headers: { "Content-Length": String(50 * MB + 1) },
    }),
    "files.previewTooLarge 50",
  ],
] as const)(
  "rejects a denied or oversized response before reading it",
  async (res, message) => {
    fetchURL.mockResolvedValueOnce(res);
    const { file, loadError } = openViewer();
    await vi.waitFor(() => expect(loadError.value).toBe(message));
    expect(file.value).toBeNull();
    expect(res.bodyUsed).toBe(false);
    expect(fetchURL.mock.calls[0][1].signal.aborted).toBe(true);
  }
);

it("stops an oversized stream even if its declared size is small", async () => {
  const cancel = vi.fn();
  let chunks = 0;
  const chunk = new Uint8Array(MB);
  const body = new ReadableStream({
    pull(controller) {
      if (++chunks <= 10) controller.enqueue(chunk);
      else controller.close();
    },
    cancel,
  });
  fetchURL.mockResolvedValueOnce(
    new Response(body, { headers: { "Content-Length": "10" } })
  );
  const { file, loadError } = openViewer({ extension: ".CSV" });
  await vi.waitFor(() =>
    expect(loadError.value).toBe("files.previewTooLarge 5")
  );
  expect(cancel).toHaveBeenCalledOnce();
  expect(chunks).toBeLessThan(10);
  expect(file.value).toBeNull();
});

it("accepts exactly the limit without a Content-Length header", async () => {
  const data = new Uint8Array(5 * MB);
  data[data.length - 1] = 42;
  fetchURL.mockResolvedValueOnce(new Response(data));
  const { file, loadError } = openViewer({
    extension: ".csv",
    size: data.length,
  });
  await vi.waitFor(() => expect(file.value?.byteLength).toBe(data.length));
  expect(new Uint8Array(file.value!).at(-1)).toBe(42);
  expect(loadError.value).toBe("");
});

it("checks the final buffer when response streaming is unavailable", async () => {
  fetchURL.mockResolvedValueOnce({
    status: 200,
    headers: new Headers(),
    arrayBuffer: async () => new ArrayBuffer(5 * MB + 1),
  });
  const { file, loadError } = openViewer({ extension: ".csv" });
  await vi.waitFor(() =>
    expect(loadError.value).toBe("files.previewTooLarge 5")
  );
  expect(file.value).toBeNull();
});

it("cancels the active response stream on close", async () => {
  const cancel = vi.fn();
  fetchURL.mockResolvedValueOnce(new Response(new ReadableStream({ cancel })));
  const { scope, loadError } = openViewer();
  await nextTick();
  scope.stop();
  await vi.waitFor(() => expect(cancel).toHaveBeenCalledOnce());
  expect(loadError.value).toBe("");
});
