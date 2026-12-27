import { expect, it } from "vitest";
import {
  decodeDocumentText,
  looksLikeHtmlDocument,
} from "@/utils/wordExportedHtml";

const encode = (text: string) => new TextEncoder().encode(text);

it.each([
  '<meta charset="GBK">',
  '<META http-equiv="Content-Type" content="text/html; charset=gb2312">',
])("decodes Chinese text using %s", (meta) => {
  const buffer = new Uint8Array([
    ...encode(`<html><head>${meta}</head><body>`),
    0xd6,
    0xd0,
    0xce,
    0xc4,
    ...encode("</body></html>"),
  ]).buffer;
  expect(looksLikeHtmlDocument(buffer)).toBe(true);
  expect(decodeDocumentText(buffer)).toContain("<body>中文</body>");
});

it("uses the BOM before a stale declaration and tolerates unknown encodings", () => {
  const text = "<html><meta charset=gbk>中文</html>";
  expect(decodeDocumentText(encode("\ufeff" + text).buffer)).toBe(text);
  expect(
    decodeDocumentText(encode(text.replace("gbk", "unknown")).buffer)
  ).toContain("中文");
});

it("recognizes UTF-16 exports with or without a byte order mark", () => {
  const text = "<html><body>中文</body></html>";
  for (const bom of ["", "\ufeff"]) {
    const bytes = new Uint8Array(
      new Uint16Array(Array.from(bom + text, (c) => c.charCodeAt(0))).buffer
    );
    expect(looksLikeHtmlDocument(bytes.buffer)).toBe(true);
    expect(decodeDocumentText(bytes.buffer)).toBe(text);
  }
});

it("keeps binary and ZIP-based Word files on their original parser", () => {
  for (const header of [
    [0xd0, 0xcf, 0x11, 0xe0],
    [0x50, 0x4b, 0x03, 0x04],
  ]) {
    expect(
      looksLikeHtmlDocument(
        new Uint8Array([...header, ...encode("<html>")]).buffer
      )
    ).toBe(false);
  }
});
