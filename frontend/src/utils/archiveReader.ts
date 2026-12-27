import {
  canExtractEntry,
  protectedArchiveFormat,
  type ArchiveItem,
} from "./archiveLimits";
import type { ArchiveRequest, ArchiveResponse } from "./archive.worker";

export function openArchiveReader(
  buffer: ArrayBuffer,
  filename: string,
  messages: { limit: string; failed: string }
) {
  const detected = protectedArchiveFormat(buffer);
  const format =
    detected ??
    (/\.rar$/i.test(filename)
      ? "rar"
      : /\.7z$/i.test(filename)
        ? "7z"
        : undefined);
  if (!format) return;

  let password = "";
  let closed = false;
  let cancel: (() => void) | undefined;
  const run = (entry?: ArchiveItem) =>
    new Promise<ArchiveItem[] | Uint8Array>((resolve, reject) => {
      if (closed) return reject(new Error(messages.failed));
      if (entry && !canExtractEntry(entry.size))
        return reject(new Error(messages.limit));
      cancel?.();
      const worker = new Worker(
        new URL("./archive.worker.ts", import.meta.url),
        { type: "module" }
      );
      const finish = () => {
        clearTimeout(timer);
        worker.terminate();
        cancel = undefined;
      };
      const fail = (message: string) => {
        finish();
        reject(new Error(message));
      };
      const timer = setTimeout(() => fail(messages.limit), 30_000);
      cancel = () => fail(messages.failed);
      worker.onerror = () => fail(messages.failed);
      worker.onmessageerror = () => fail(messages.failed);
      worker.onmessage = ({ data }: MessageEvent<ArchiveResponse>) => {
        if ("error" in data) {
          if (data.error === "Incorrect password") return fail(data.error);
          return fail(
            data.error === "ARCHIVE_LIMIT" ? messages.limit : messages.failed
          );
        }
        finish();
        resolve(data.result);
      };
      worker.postMessage({
        data: buffer,
        format,
        password,
        entry,
      } satisfies ArchiveRequest);
    });

  return {
    usePassword(value: string) {
      password = value;
    },
    close() {
      closed = true;
      password = "";
      cancel?.();
    },
    async list(prompt: (retry: boolean) => Promise<void>) {
      let items;
      for (;;) {
        try {
          items = await run();
          break;
        } catch (error) {
          if (
            closed ||
            !(error instanceof Error) ||
            error.message !== "Incorrect password"
          )
            throw error;
          await prompt(!!password);
        }
      }
      if (!Array.isArray(items)) throw new Error(messages.failed);
      const encrypted = !!password || items.some((item) => item.encrypted);
      if (encrypted && !password) await prompt(false);
      const files = Object.create(null);
      for (const item of items) {
        const name = item.path.split("/").pop() || item.path;
        files[item.path] = {
          name,
          size: item.size,
          async extract() {
            const result = await run(item);
            if (Array.isArray(result) || result.byteLength !== item.size)
              throw new Error(messages.limit);
            return new File([result.buffer as ArrayBuffer], name);
          },
        };
      }
      return { files, encrypted };
    },
  };
}
