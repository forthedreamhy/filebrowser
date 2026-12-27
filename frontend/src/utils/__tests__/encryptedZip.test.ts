import {
  TextReader,
  Uint8ArrayWriter,
  ZipReader,
  ZipWriter,
  type Entry,
} from "@zip.js/zip.js";
import { afterEach, expect, it, vi } from "vitest";
import { archiveEntryLimit } from "../archiveLimits";
import { listEncryptedZip, readEncryptedZip } from "../encryptedZip";

const path = "文档/说明.txt";
const text = "中文内容\n".repeat(120);
const encoded = new TextEncoder().encode(text);
afterEach(() => vi.restoreAllMocks());

async function sample(zipCrypto: boolean) {
  const password = crypto.randomUUID();
  const writer = new ZipWriter(new Uint8ArrayWriter(), {
    useWebWorkers: false,
  });
  await writer.add("文档/", undefined, { directory: true });
  await writer.add("说明.txt", new TextReader("abc"));
  await writer.add(path, new TextReader(text), { zipCrypto, password });
  return { password, data: await writer.close() };
}

it.each([true, false])(
  "lists mixed ZIP entries and reads only the selected path (ZipCrypto=%s)",
  async (zipCrypto) => {
    const { data, password } = await sample(zipCrypto);
    expect(await listEncryptedZip(data)).toEqual([
      { path: "说明.txt", size: 3, encrypted: false },
      { path, size: encoded.length, encrypted: true },
    ]);
    await expect(
      readEncryptedZip(data, path, crypto.randomUUID(), encoded.length)
    ).rejects.toThrow("Incorrect password");
    expect(
      await readEncryptedZip(data, path, password, encoded.length)
    ).toEqual(encoded);
    expect(await readEncryptedZip(data, "说明.txt", password, 3)).toEqual(
      new TextEncoder().encode("abc")
    );
  }
);

it("rejects mismatched sizes and invalid budgets before allocating the output", async () => {
  const { data, password } = await sample(false);
  for (const size of [
    -1,
    NaN,
    encoded.length - 1,
    encoded.length + 1,
    archiveEntryLimit + 1,
  ]) {
    await expect(readEncryptedZip(data, path, password, size)).rejects.toThrow(
      "ARCHIVE_LIMIT"
    );
  }
});

it("counts folders towards the directory budget", async () => {
  vi.spyOn(ZipReader.prototype, "getEntriesGenerator").mockImplementation(
    async function* () {
      for (let index = 0; index < 10001; index++)
        yield {
          directory: true,
          filename: "folder/",
          uncompressedSize: 0,
        } as Entry;
    }
  );
  await expect(listEncryptedZip(new Uint8Array())).rejects.toThrow(
    "ARCHIVE_LIMIT"
  );
});

it("stops an over-budget output stream at the first extra byte", async () => {
  let finished = false;
  vi.spyOn(ZipReader.prototype, "getEntriesGenerator").mockImplementation(
    async function* () {
      yield {
        filename: path,
        uncompressedSize: 2,
        compressedSize: 1,
        async getData(destination: WritableStream<Uint8Array>) {
          const writer = destination.getWriter();
          await writer.write(new Uint8Array(2));
          await writer.write(new Uint8Array(1));
          finished = true;
        },
      } as Entry;
    }
  );
  await expect(
    readEncryptedZip(new Uint8Array(1), path, crypto.randomUUID(), 2)
  ).rejects.toThrow("ARCHIVE_LIMIT");
  expect(finished).toBe(false);
});
