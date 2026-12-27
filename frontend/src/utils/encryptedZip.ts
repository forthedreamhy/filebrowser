import {
  ERR_CODEC_OUT_OF_MEMORY,
  ERR_ENCRYPTED,
  ERR_ENTRY_DATA_OUT_OF_BOUNDS,
  ERR_INVALID_COMPRESSED_DATA,
  ERR_INVALID_CRC32,
  ERR_INVALID_PASSWORD,
  ERR_INVALID_UNCOMPRESSED_SIZE,
  Uint8ArrayReader,
  ZipReader,
  type CreateReadableOptions,
} from "@zip.js/zip.js";
import {
  canExtractEntry,
  directoryBudget,
  type ArchiveItem,
} from "./archiveLimits";

// Bound each decoder input independently of zip.js global settings.
class PreviewReader extends Uint8ArrayReader {
  override createReadable(options?: CreateReadableOptions) {
    return super.createReadable({ ...options, chunkSize: 8 * 1024 });
  }
}

async function* entries(data: Uint8Array) {
  const reader = new ZipReader(new PreviewReader(data), {
    useWebWorkers: false,
    checkCrc32: true,
    checkLocalFilename: true,
    normalizeFilename: (name) => name.replace(/\\/g, "/"),
    decodeText(raw, encoding, type) {
      // zip.js already recognizes flagged and unflagged UTF-8 names.
      if (
        type !== "filename" ||
        encoding !== "cp437" ||
        !raw.some((byte) => byte > 127)
      )
        return;
      try {
        const name = new TextDecoder("gb18030", { fatal: true }).decode(raw);
        if (/[\u3400-\u9fff]/.test(name)) return name;
      } catch {
        // Keep the library's legacy code page for other filenames.
      }
    },
  });
  try {
    const account = directoryBudget();
    for await (const entry of reader.getEntriesGenerator()) {
      account(entry.filename, entry.uncompressedSize);
      if (!entry.directory) yield entry;
    }
  } finally {
    await reader.close();
  }
}

export async function listEncryptedZip(data: Uint8Array) {
  const result: ArchiveItem[] = [];
  for await (const entry of entries(data)) {
    result.push({
      path: entry.filename,
      size: entry.uncompressedSize,
      encrypted: entry.encrypted,
    });
  }
  return result;
}

export async function readEncryptedZip(
  data: Uint8Array,
  path: string,
  password: string,
  size: number
): Promise<Uint8Array> {
  if (!canExtractEntry(size)) throw new Error("ARCHIVE_LIMIT");

  for await (const entry of entries(data)) {
    if (entry.filename !== path) continue;
    if (
      entry.uncompressedSize !== size ||
      entry.compressedSize > data.byteLength
    )
      throw new Error("ARCHIVE_LIMIT");
    if (entry.encrypted && !password) throw new Error("Incorrect password");
    const result = new Uint8Array(size);
    let offset = 0;
    const destination = new WritableStream<Uint8Array>({
      write(chunk) {
        if (chunk.byteLength > size - offset) throw new Error("ARCHIVE_LIMIT");
        result.set(chunk, offset);
        offset += chunk.byteLength;
      },
    });
    try {
      await entry.getData(destination, { password });
    } catch (error) {
      const message = error instanceof Error ? error.message : "";
      if (
        [
          ERR_INVALID_UNCOMPRESSED_SIZE,
          ERR_ENTRY_DATA_OUT_OF_BOUNDS,
          ERR_CODEC_OUT_OF_MEMORY,
        ].includes(message)
      )
        throw new Error("ARCHIVE_LIMIT");
      if (
        message === ERR_INVALID_PASSWORD ||
        message === ERR_ENCRYPTED ||
        (entry.zipCrypto &&
          (message === ERR_INVALID_CRC32 ||
            message === ERR_INVALID_COMPRESSED_DATA))
      )
        throw new Error("Incorrect password");
      throw error;
    }
    if (offset !== size) throw new Error("ARCHIVE_LIMIT");
    return result;
  }
  throw new Error("Archive entry not found");
}
