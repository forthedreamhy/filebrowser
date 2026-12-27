import { Buffer } from "node:buffer";
import { crc32, deflateRawSync } from "node:zlib";
import { expect, it } from "vitest";
import {
  createSpreadsheetParserContext,
  handleSpreadsheetWorkerRequest,
} from "@file-viewer/renderer-spreadsheet/worker/sheetjs";
import { spreadsheetPreview, checkArchiveContents } from "../archiveLimits";

// Use an actual workbook with descriptors written after each entry, as a
// streaming ZIP writer does when the final sizes aren't known in advance.
function workbook(mode: "store" | "signed" | "unsigned" | "deflate") {
  const parts = {
    "[Content_Types].xml":
      '<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>',
    "xl/workbook.xml":
      '<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="订单" sheetId="1" r:id="rId1"/></sheets></workbook>',
    "xl/_rels/workbook.xml.rels":
      '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>',
    "xl/worksheets/sheet1.xml":
      '<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><dimension ref="A1:A1"/><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>中文内容</t></is></c></row></sheetData></worksheet>',
  };
  const local: Buffer[] = [],
    directory: Buffer[] = [];
  let offset = 0;
  const stream = mode !== "store";
  for (const [name, text] of Object.entries(parts)) {
    const bytes = Buffer.from(text);
    const body = mode === "deflate" ? deflateRawSync(bytes) : bytes;
    const header = Buffer.alloc(30 + name.length);
    header.writeUInt32LE(0x04034b50);
    header.writeUInt16LE(20, 4);
    header.writeUInt16LE(stream ? 8 : 0, 6);
    header.writeUInt16LE(mode === "deflate" ? 8 : 0, 8);
    header.writeUInt32LE(crc32(bytes), 14);
    header.writeUInt32LE(body.length, 18);
    header.writeUInt32LE(bytes.length, 22);
    header.writeUInt16LE(name.length, 26);
    header.write(name, 30);
    const entry = Buffer.alloc(46 + name.length);
    entry.writeUInt32LE(0x02014b50);
    header.copy(entry, 6, 4, 30);
    entry.writeUInt32LE(offset, 42);
    entry.write(name, 46);
    directory.push(entry);
    local.push(header, body);
    offset += header.length + body.length;
    if (stream) {
      const descriptor = Buffer.alloc(mode === "unsigned" ? 12 : 16);
      if (descriptor.length === 16) descriptor.writeUInt32LE(0x08074b50);
      header.copy(descriptor, descriptor.length - 12, 14, 26);
      header.fill(0, 14, 26);
      local.push(descriptor);
      offset += descriptor.length;
    }
  }
  const end = Buffer.alloc(22);
  end.writeUInt32LE(0x06054b50);
  end.writeUInt16LE(directory.length, 8);
  end.writeUInt16LE(directory.length, 10);
  end.writeUInt32LE(Buffer.concat(directory).length, 12);
  end.writeUInt32LE(offset, 16);
  return new Uint8Array(Buffer.concat([...local, ...directory, end])).buffer;
}

it.each(["signed", "unsigned", "store", "deflate"] as const)(
  "opens and searches %s XLSX without changing downloaded bytes",
  async (mode) => {
    const source = workbook(mode);
    const original = source.slice(0);
    const context = createSpreadsheetParserContext();
    const preview = spreadsheetPreview(source);
    const [response] = await handleSpreadsheetWorkerRequest(context, {
      type: "parseWorkbook",
      payload: { fileType: "xlsx", filename: "订单.xlsx", workbook: preview },
    });
    expect(response.type).toBe("sheets");
    expect(context.sheets[0].name).toBe("订单");
    const [search] = await handleSpreadsheetWorkerRequest(context, {
      type: "searchWorkbook",
      payload: { query: "中文内容" },
    });
    expect(search.payload?.matches).toHaveLength(1);
    expect(new Uint8Array(source)).toEqual(new Uint8Array(original));
    expect(preview === source).toBe(mode === "store" || mode === "deflate");
    expect(await checkArchiveContents(source)).toBe(true);
  }
);

it("leaves inconsistent descriptors alone and stops at the directory", () => {
  const source = workbook("signed");
  const view = new DataView(source);
  const directory = view.getUint32(source.byteLength - 6, true);
  view.setUint32(directory + 42, source.byteLength - 2, true);
  expect(spreadsheetPreview(source)).toBe(source);
  const broken = workbook("signed");
  const bytes = new Uint8Array(broken);
  const index = Buffer.from(bytes).indexOf(Buffer.from([0x50, 0x4b, 7, 8]));
  bytes[index + 4] ^= 1;
  expect(new DataView(spreadsheetPreview(broken)).getUint32(18, true)).toBe(0);
});

it("compares actual DEFLATE output against the declared size", async () => {
  const buffer = workbook("deflate");
  const view = new DataView(buffer);
  const first = view.getUint32(buffer.byteLength - 6, true);
  view.setUint32(first + 24, view.getUint32(first + 24, true) - 1, true);
  expect(await checkArchiveContents(buffer)).toBe(false);
});
