import SevenZip, { type FileSystem } from "7z-wasm";
import {
  canExtractEntry,
  directoryBudget,
  type ArchiveItem,
} from "./archiveLimits";

const maxHeap = 256 * 1024 * 1024;

// The pinned Emscripten runtime rounds a requested growth up by at most 20%
// of the previous heap. Limit the dictionary and other native allocations too.
function instantiate(module: WebAssembly.Module, imports: WebAssembly.Imports) {
  const env = imports.env;
  const resize = env.emscripten_resize_heap;
  if (typeof resize !== "function") throw new Error("ARCHIVE_LIMIT");
  env.emscripten_get_heap_max = () => maxHeap;
  env.emscripten_resize_heap = (size: number) => {
    if (size >>> 0 > maxHeap || memory.buffer.byteLength * 1.2 > maxHeap)
      throw new Error("ARCHIVE_LIMIT");
    return resize(size);
  };
  const instance = new WebAssembly.Instance(module, imports);
  const memory = instance.exports.memory as WebAssembly.Memory;
  return instance;
}

// Parse the technical list as it is printed. Do not retain comments, encryption
// metadata or full command output. Count folders before filtering the result.
export function sevenDirectory() {
  const files: ArchiveItem[] = [];
  const account = directoryBudget();
  let path = "",
    size = NaN,
    folder = false,
    encrypted = false;
  function finish() {
    if (!path) return;
    account(path, size);
    if (!folder) files.push({ path, size, encrypted });
    path = "";
    size = NaN;
    folder = encrypted = false;
  }
  function line(text: string) {
    if (text.startsWith("Path = ")) {
      finish();
      path = text.slice(7);
    } else if (text.startsWith("Size = ")) size = Number(text.slice(7));
    else if (text === "Encrypted = +") encrypted = true;
    else if (text === "Folder = +" || text.startsWith("Attributes = D"))
      folder = true;
    else if (!text) finish();
  }
  return {
    line,
    result: () => {
      finish();
      return files;
    },
  };
}

// -so writes raw bytes. Intercept the worker's stdout stream before MEMFS
// materializes a file, and never allocate more than the validated entry size.
export function entryOutput(size: number) {
  if (!canExtractEntry(size)) throw new Error("ARCHIVE_LIMIT");
  const bytes = new Uint8Array(size);
  let written = 0;
  return {
    write(
      _stream: unknown,
      source: Uint8Array,
      offset: number,
      length: number
    ) {
      if (length > size - written) throw new Error("ARCHIVE_LIMIT");
      bytes.set(source.subarray(offset, offset + length), written);
      written += length;
      return length;
    },
    result() {
      if (written !== size) throw new Error("ARCHIVE_LIMIT");
      return bytes;
    },
  };
}

interface WorkerFS extends FileSystem {
  getStream(fd: number): {
    stream_ops: { write: ReturnType<typeof entryOutput>["write"] };
  };
}

export async function readSevenZip(
  wasm: WebAssembly.Module,
  data: Uint8Array,
  format: "7z" | "rar",
  password: string,
  entry?: ArchiveItem
) {
  const directory = sevenDirectory();
  const sink = entry && entryOutput(entry.size);
  let needsPassword = false;
  let overBudget = false;
  const options = {
    instantiateWasm(
      imports: WebAssembly.Imports,
      receive: (instance: WebAssembly.Instance) => void
    ) {
      receive(instantiate(wasm, imports));
    },
    stdin() {
      needsPassword = true;
      throw new Error("Incorrect password");
    },
    print: directory.line,
    printErr(message: string) {
      if (/wrong password|password required/i.test(message))
        needsPassword = true;
      if (/out of memory|not enough memory/i.test(message)) overBudget = true;
    },
  };
  const zip = await SevenZip(options);
  const name = "input." + format;
  zip.FS.writeFile(name, data);
  if (sink) {
    const output = (zip.FS as WorkerFS).getStream(1);
    output.stream_ops = { ...output.stream_ops, write: sink.write };
  }
  // In-memory WASM invocation only. Disable wildcard expansion and switches
  // for paths. No entry is written to the host or worker filesystem.
  const args = entry ? ["e", "-so", "-spd", "-ssc"] : ["l", "-slt", "-ba"];
  if (password) args.push("-p" + password);
  args.push("-mmt=1", "-bd", "-sccUTF-8", "--", name);
  if (entry) args.push(entry.path);
  try {
    const status = zip.callMain(args) as unknown as number;
    if (status || needsPassword || overBudget) throw new Error("READ_ERROR");
  } catch (error) {
    if (
      overBudget ||
      (error instanceof Error && error.message === "ARCHIVE_LIMIT")
    )
      throw new Error("ARCHIVE_LIMIT");
    // Encrypted headers cause 7zz to exit before it can print the directory.
    if (needsPassword || (password && typeof error === "number"))
      throw new Error("Incorrect password");
    throw new Error("READ_ERROR");
  }
  return sink ? sink.result() : directory.result();
}
