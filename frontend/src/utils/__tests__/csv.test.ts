import { describe, expect, it, vi } from "vitest";
import {
  maxTableHeight,
  parseCsv,
  parseCsvPreview,
  rowHeight,
  rowWindow,
} from "../csv";
import { isEncodableResponse, makeRawResource } from "../encodings";
import { documentFormat, exceedsPreviewLimit } from "../preview";

describe("CSV preview", () => {
  const options = { encoding: "utf-8", delimiter: [",", ";"] };
  it("handles blank files, BOM, quoted separators and uneven records", () => {
    expect(parseCsv({ ...options, content: "\r\n\r\n" })).toEqual({
      headers: [],
      rows: [],
    });
    expect(parseCsv({ ...options, content: '\ufeffa;b\n"1,2";3\n4' })).toEqual({
      headers: ["a", "b"],
      rows: [["1,2", "3"], ["4"]],
    });
    expect(
      parseCsv({ ...options, delimiter: [";"], content: "a,b;c" }).headers
    ).toEqual(["a,b", "c"]);
    expect(() => parseCsv({ ...options, content: 'a,b\n"broken' })).toThrow();
  });
  it("keeps the original bytes for encoding changes", () => {
    const content = new Uint8Array([0xd6, 0xd0, 0xce, 0xc4, 10, 49]).buffer;
    expect(parseCsv({ ...options, content, encoding: "gbk" }).headers).toEqual([
      "中文",
    ]);
    expect(parseCsv({ ...options, content }).headers).not.toEqual(["中文"]);
  });
  it("stops at a wide row before parsing later records", () => {
    const parse = (content: string) => parseCsv({ ...options, content });
    expect(parse(",".repeat(255)).headers).toHaveLength(256);
    expect(parse('a\n"' + ",".repeat(500) + '"').rows[0]).toHaveLength(1);
    expect(() => parse(",".repeat(256))).toThrow("CSV preview limit");
    expect(() => parse("a\n" + ";".repeat(256) + '\n"broken')).toThrow(
      "CSV preview limit"
    );
  });
  it("bounds row count and cell count even when the file is small", () => {
    const parse = (content: string) => parseCsv({ ...options, content });
    expect(() => parse("a\n" + "1\n".repeat(200001))).toThrow(
      "CSV preview limit"
    );
    expect(() => parse((",".repeat(99) + "\n").repeat(10002))).toThrow(
      "CSV preview limit"
    );
  });
  it("reports limits separately from malformed data both locally and in the worker", async () => {
    const postMessage = vi.fn();
    const worker = { postMessage, onmessage: vi.fn() };
    vi.stubGlobal("self", worker);
    try {
      await import("../csv.worker");
      for (const [content, expected] of [
        [";".repeat(150000), "limit"],
        ["a\n" + "x".repeat(300000), "limit"],
        ['a\n"broken', null],
        ["a\n1", { headers: ["a"], rows: [["1"]] }],
      ] as const) {
        const data = { ...options, content };
        expect(parseCsvPreview(data)).toEqual(expected);
        worker.onmessage({ data });
        expect(postMessage).toHaveBeenLastCalledWith(expected);
      }
    } finally {
      vi.unstubAllGlobals();
    }
  });
  it("limits DOM rows on very tall screens", () => {
    const { start, end } = rowWindow(200000, 5000, 8000);
    expect(end - start).toBeLessThanOrEqual(100);
    const bottom = 200000 * rowHeight - maxTableHeight;
    expect(rowWindow(200000, bottom, maxTableHeight).end).toBe(200000);
  });
  it("keeps the visible range bounded even at both ends of a long file", () => {
    const { rows } = parseCsv({
      ...options,
      content: "a,b,c,d\n" + "中文,2,3,4\n".repeat(30000),
    });
    expect(rows).toHaveLength(30000);
    for (const index of [0, 15000, 29999]) {
      const { start, end } = rowWindow(rows.length, index * rowHeight, 700);
      expect(start).toBeGreaterThanOrEqual(0);
      expect(end).toBeLessThanOrEqual(rows.length);
      expect(start).toBeLessThanOrEqual(index);
      expect(end).toBeGreaterThan(index);
      expect(end - start).toBeLessThan(30);
    }
    expect(rowWindow(10, 0, 100)).toEqual({ start: 0, end: 10 });
  });
  it("decodes the file path once and preserves upper-case extensions", async () => {
    const path = "/分析/a%20b #1.CSV";
    const encoded = path.split("/").map(encodeURIComponent).join("/");
    expect(isEncodableResponse(encoded)).toBe(true);
    const file = await makeRawResource(new Response("x,y"), encoded);
    expect(file).toMatchObject({
      path,
      name: "a%20b #1.CSV",
      content: "x,y",
      url: "/files" + encoded,
    });
    expect(documentFormat(file.extension)?.kind).toBe("csv");
    expect(exceedsPreviewLimit(file.extension, 5 * 1024 * 1024)).toBe(false);
    expect(exceedsPreviewLimit(file.extension, 5 * 1024 * 1024 + 1)).toBe(true);
  });
});
