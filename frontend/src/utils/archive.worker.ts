import wasmURL from "7z-wasm/7zz.wasm?url";
import type { ArchiveItem } from "./archiveLimits";
import { listEncryptedZip, readEncryptedZip } from "./encryptedZip";
import { readSevenZip } from "./sevenZip";

export interface ArchiveRequest {
  data: ArrayBuffer;
  format: "zip" | "rar" | "7z";
  entry?: ArchiveItem;
  password: string;
}

export type ArchiveResponse =
  | { result: ArchiveItem[] | Uint8Array }
  | { error: "ARCHIVE_LIMIT" | "Incorrect password" | "READ_ERROR" };

async function read({ data, format, entry, password }: ArchiveRequest) {
  const bytes = new Uint8Array(data);
  if (format === "zip") {
    return entry
      ? readEncryptedZip(bytes, entry.path, password, entry.size)
      : listEncryptedZip(bytes);
  }
  const response = await fetch(wasmURL);
  if (!response.ok) throw new Error("READ_ERROR");
  const wasm = await WebAssembly.compile(await response.arrayBuffer());
  return readSevenZip(wasm, bytes, format, password, entry);
}

// One operation per worker. Only return normalized failure codes to the UI.
self.onmessage = async ({ data }: MessageEvent<ArchiveRequest>) => {
  try {
    const result = await read(data);
    self.postMessage(
      { result },
      { transfer: Array.isArray(result) ? [] : [result.buffer] }
    );
  } catch (e) {
    const msg = e instanceof Error ? e.message : "";
    const error =
      msg === "ARCHIVE_LIMIT" || msg === "Incorrect password"
        ? msg
        : "READ_ERROR";
    self.postMessage({ error });
  }
};
