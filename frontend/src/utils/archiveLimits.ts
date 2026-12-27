import { checkExpandedBytes } from "./decompression";

const MB = 1024 * 1024;
export const archiveEntryLimit = 32 * MB;
export const maxEntries = 10_000;
const maxPartSize = 100 * MB;
const maxExpandedSize = 256 * MB;

export interface ArchiveItem {
  path: string;
  size: number;
  encrypted: boolean;
}

export function canExtractEntry(size: number) {
  return Number.isSafeInteger(size) && size >= 0 && size <= archiveEntryLimit;
}

// Account for directory records too, before posting a large list to the UI.
export function directoryBudget() {
  let count = 0,
    expanded = 0,
    names = 0;
  return (path: string, size: number) => {
    expanded += size;
    names += path.length;
    if (
      ++count > maxEntries ||
      !Number.isSafeInteger(size) ||
      size < 0 ||
      size > maxPartSize ||
      expanded > maxExpandedSize ||
      names > 2 * MB
    )
      throw new Error("ARCHIVE_LIMIT");
  };
}

// We only need to compare against small budgets. A non-zero high word is
// always over budget, even in browsers without DataView.getBigUint64.
function zip64(view: DataView, offset: number) {
  return view.getUint32(offset + 4, true)
    ? Infinity
    : view.getUint32(offset, true);
}

function zip64Field(view: DataView, start: number, end: number, index: number) {
  for (let pos = start; pos + 4 <= end; ) {
    const tag = view.getUint16(pos, true);
    const length = view.getUint16(pos + 2, true);
    pos += 4;
    if (pos + length > end) break;
    if (tag === 1 && length >= (index + 1) * 8)
      return zip64(view, pos + index * 8);
    pos += length;
  }
  return Infinity;
}

interface ZipPart {
  local: number;
  header: number;
  start: number;
  end: number;
  directory: number;
  method: number;
  size: number;
}

// Inspect the central directory without decoding file names or payloads.
// ZIP64 fields only occur for the corresponding saturated 32-bit values.
function checkZip(
  view: DataView,
  visit?: (part: ZipPart) => boolean,
  encrypted?: () => void
) {
  // End-of-central-directory is followed by at most 65535 comment bytes.
  let end = view.byteLength - 22;
  const earliest = Math.max(0, end - 65535);
  while (
    end >= earliest &&
    (view.getUint32(end, true) !== 0x06054b50 ||
      end + 22 + view.getUint16(end + 20, true) !== view.byteLength)
  )
    end--;
  if (end < earliest) return false;

  let count = view.getUint16(end + 10, true);
  let length = view.getUint32(end + 12, true);
  let pos = view.getUint32(end + 16, true);
  if (end >= 20 && view.getUint32(end - 20, true) === 0x07064b50) {
    const record = zip64(view, end - 12);
    if (record + 56 > end - 20 || view.getUint32(record, true) !== 0x06064b50)
      return false;
    end = record;
    count = zip64(view, record + 32);
    length = zip64(view, record + 40);
    pos = zip64(view, record + 48);
  }
  const directory = pos;
  const stop = pos + length;
  if (count > maxEntries || stop > end) return false;

  let expanded = 0;
  for (let i = 0; i < count; i++) {
    if (pos + 46 > stop || view.getUint32(pos, true) !== 0x02014b50)
      return false;
    const extra = pos + 46 + view.getUint16(pos + 28, true);
    const extraEnd = extra + view.getUint16(pos + 30, true);
    const next = extraEnd + view.getUint16(pos + 32, true);
    if (next > stop) return false;
    let index = 0;
    const field = (offset: number) => {
      const value = view.getUint32(pos + offset, true);
      return value === 0xffffffff
        ? zip64Field(view, extra, extraEnd, index++)
        : value;
    };
    const size = field(24);
    expanded += size;
    if (size > maxPartSize || expanded > maxExpandedSize) return false;
    const flags = view.getUint16(pos + 8, true);
    if (flags & 0x2041) encrypted?.();
    if (visit) {
      const packed = field(20);
      const local = field(42);
      if (local + 30 > directory || view.getUint32(local, true) !== 0x04034b50)
        return false;
      const start =
        local +
        30 +
        view.getUint16(local + 26, true) +
        view.getUint16(local + 28, true);
      const end = start + packed;
      const method = view.getUint16(pos + 10, true);
      if (
        end > directory ||
        method !== view.getUint16(local + 8, true) ||
        ((flags ^ view.getUint16(local + 6, true)) & 0x2041) !== 0
      )
        return false;
      // Password-protected entries are opened by the archive renderer.
      if (!(flags & 0x2041)) {
        if (
          (method === 0 && size !== packed) ||
          !visit({ local, header: pos, start, end, directory, method, size })
        )
          return false;
      }
    }
    pos = next;
  }
  return pos === stop;
}

export function protectedArchiveFormat(buffer: ArrayBuffer) {
  if (buffer.byteLength < 4) return;
  const view = new DataView(buffer);
  const signature = view.getUint32(0);
  if (signature === 0x52617221) return "rar";
  if (signature === 0x377abcaf) return "7z";
  if (signature !== 0x504b0304) return;
  let encrypted = false;
  if (
    !checkZip(view, undefined, () => {
      encrypted = true;
    })
  )
    throw new Error("ARCHIVE_LIMIT");
  if (encrypted) return "zip";
}

export function withinArchiveLimits(
  buffer: ArrayBuffer,
  visit?: (part: ZipPart) => boolean
) {
  const view = new DataView(buffer);
  if (view.byteLength < 4) return true;
  // The gzip trailer records the expanded size of the last member modulo 2^32.
  if (view.getUint16(0) === 0x1f8b)
    return view.getUint32(view.byteLength - 4, true) <= maxExpandedSize;
  const signature = view.getUint32(0, true);
  if (signature === 0x04034b50 || signature === 0x06054b50)
    return checkZip(view, visit);
  return true;
}

export async function checkArchiveContents(
  buffer: ArrayBuffer,
  signal?: AbortSignal
) {
  if (signal?.aborted) throw signal.reason;
  const deflated: ZipPart[] = [];
  if (
    !withinArchiveLimits(buffer, (part) => {
      if (part.method === 8) deflated.push(part);
      return true;
    })
  )
    return false;
  if (buffer.byteLength >= 2 && new DataView(buffer).getUint16(0) === 0x1f8b)
    return checkExpandedBytes(
      new Uint8Array(buffer),
      "gzip",
      maxExpandedSize,
      signal
    );
  // Only one stream at a time. The directory bound already covers the sum
  // of these sizes, so each decoded part must match its own advertised size.
  for (const { start, end, size } of deflated) {
    if (signal?.aborted) throw signal.reason;
    if (
      !(await checkExpandedBytes(
        new Uint8Array(buffer, start, end - start),
        "deflate-raw",
        size,
        signal
      ))
    )
      return false;
  }
  return true;
}

// For streamed STORE entries the spreadsheet parser uses the local size
// before it reaches the data descriptor. Restore that one field only in the
// input passed to the renderer. The original stays available for download.
export function spreadsheetPreview(buffer: ArrayBuffer) {
  const view = new DataView(buffer);
  let copy: DataView<ArrayBuffer> | undefined;
  const valid = withinArchiveLimits(
    buffer,
    ({ local, header, end, directory, method, size }) => {
      const flags = view.getUint16(header + 8, true);
      if (
        method !== 0 ||
        !size ||
        !(flags & 8) ||
        flags !== view.getUint16(local + 6, true) ||
        view.getUint32(local + 18, true) !== 0
      )
        return true;
      const nameLength = view.getUint16(header + 28, true);
      if (nameLength !== view.getUint16(local + 26, true)) return true;
      for (let i = 0; i < nameLength; i++) {
        if (view.getUint8(header + 46 + i) !== view.getUint8(local + 30 + i))
          return true;
      }
      if (end + 12 > directory) return true;
      const descriptor =
        view.getUint32(end, true) === 0x08074b50 ? end + 4 : end;
      if (
        descriptor + 12 > directory ||
        view.getUint32(descriptor, true) !==
          view.getUint32(header + 16, true) ||
        view.getUint32(descriptor + 4, true) !== size ||
        view.getUint32(descriptor + 8, true) !== size
      )
        return true;
      copy ??= new DataView(buffer.slice(0));
      copy.setUint32(local + 18, size, true);
      return true;
    }
  );
  return valid && copy ? copy.buffer : buffer;
}
