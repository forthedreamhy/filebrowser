import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { expect, it, vi, afterEach } from "vitest";
import { archiveEntryLimit, directoryBudget } from "../archiveLimits";
import { entryOutput, readSevenZip, sevenDirectory } from "../sevenZip";
import { openArchiveReader } from "../archiveReader";

// Two small local fixtures, a STORE RAR and a solid 7z with a Chinese filename.
const samples = {
  rar: "UmFyIRoHAM+QcwAADQAAAAAAAABilXQAgCoAJAAAACQAAAACWxnj+gAAIVAUMAoAIAAAAHJlYWRtZS50eHTmnKzlnLDpooTop4jmtYvor5XvvJrkuK3mloflhoXlrrnjgIIEsHsAAAcA",
  "7z": "N3q8ryccAASuyGKXpgAAAAAAAAAgAAAAAAAAAF8heTQBADnmnKzlnLDpooTop4jmtYvor5XvvJrkuK3mloflhoXlrrnjgILliJfkuIAs5YiX5LqMCueUsizkuZkKAAAAgTMHrg/R1LcIoJCgd17FQBiP6W1nuuDjId14Cnh/FcW2I4lhfBU3g9kGomUqPYa6O8+o3/C19r/zDeNMRwojDDSk1hwCRQdaMatSbnzXSyDj6HxUo4J9ytp/zPnOlvTpYnttBDgAFwY+AQloAAcLAQABIwMBAQVdABAAAAx2CgGt0jbCAAA=",
};
const modulePath = createRequire(import.meta.url).resolve("7z-wasm/7zz.wasm");
const wasm = new WebAssembly.Module(readFileSync(modulePath));

it.each(["rar", "7z"] as const)(
  "streams selected items from %s",
  async (format) => {
    const data = Buffer.from(samples[format], "base64");
    const items = await readSevenZip(wasm, data, format, "");
    if (!Array.isArray(items)) throw Error("missing directory");
    expect(items[0]).toEqual({
      path: "readme.txt",
      size: 36,
      encrypted: false,
    });
    const result = await readSevenZip(wasm, data, format, "", items[0]);
    expect(new TextDecoder().decode(result as Uint8Array)).toBe(
      "本地预览测试：中文内容。"
    );
    await expect(
      readSevenZip(wasm, data, format, "", {
        ...items[0],
        size: items[0].size - 1,
      })
    ).rejects.toThrow("ARCHIVE_LIMIT");
    if (format === "7z") {
      expect(items[1].path).toBe("小表.csv");
      const text = await readSevenZip(wasm, data, format, "", items[1]);
      expect(text).toHaveLength(22);
    }
  }
);

it("counts directory paths even when all entries are empty", () => {
  const account = directoryBudget();
  const name = "x".repeat(1024);
  for (let i = 0; i < 2048; i++) account(name, 0);
  expect(() => account("x", 0)).toThrow("ARCHIVE_LIMIT");
});

it("checks the directory count, individual sizes and the sum before extraction", () => {
  const list = sevenDirectory();
  for (let i = 0; i < 10000; i++) {
    list.line("Path = folder" + i);
    list.line("Attributes = D");
    list.line("Size = 0");
  }
  expect(list.result()).toEqual([]);
  list.line("Path = extra.txt");
  list.line("Size = 1");
  expect(list.result).toThrow("ARCHIVE_LIMIT");
  for (const size of [-1, NaN, 100 * 1024 * 1024 + 1])
    expect(() => directoryBudget()("x", size)).toThrow("ARCHIVE_LIMIT");
  const budget = directoryBudget();
  for (let i = 0; i < 8; i++) budget("chunk", archiveEntryLimit);
  expect(() => budget("chunk", 1)).toThrow("ARCHIVE_LIMIT");
});

it("rejects excessive and incomplete output, including a final partial chunk", () => {
  expect(() => entryOutput(archiveEntryLimit + 1)).toThrow("ARCHIVE_LIMIT");
  const sink = entryOutput(3);
  const bytes = new Uint8Array([1, 2, 3]);
  sink.write(null, bytes, 1, 2);
  expect(sink.result).toThrow("ARCHIVE_LIMIT");
  expect(() => sink.write(null, bytes, 0, 2)).toThrow("ARCHIVE_LIMIT");
  sink.write(null, bytes, 0, 1);
  expect(sink.result()).toEqual(new Uint8Array([2, 3, 1]));
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});
it("releases the decoder on timeout and cancellation without prompting for passwords", async () => {
  vi.useFakeTimers();
  const terminate = vi.fn(),
    prompt = vi.fn();
  vi.stubGlobal(
    "Worker",
    class {
      terminate = terminate;
      postMessage = vi.fn();
    }
  );
  const reader = openArchiveReader(new ArrayBuffer(12), "test.7z", {
    limit: "limit",
    failed: "failed",
  })!;
  const request = reader.list(prompt);
  vi.advanceTimersByTime(30000);
  await expect(request).rejects.toThrow("limit");
  const next = reader.list(prompt);
  reader.close();
  await expect(next).rejects.toThrow("failed");
  expect(prompt).not.toHaveBeenCalled();
  expect(terminate).toHaveBeenCalledTimes(2);
});
