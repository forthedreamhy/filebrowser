import createDOMPurify from "dompurify";

// Word / WPS 的“另存为网页(单个文件网页)”会把文档导出成 HTML 却保留 .doc
// 扩展名。这类文件不是 OLE 二进制结构,@file-viewer/doc 解析器无法处理,
// 因此按富 HTML 渲染。Word 的排版信息几乎全在内联 style 与 <style> 块里,
// 所以这里不能沿用 renderer-text 的净化器(它禁用了 style),改为用
// DOMPurify 默认配置自行净化:保留 style,剔除脚本与危险嵌入元素。
const FORBID_TAGS = [
  "script",
  "iframe",
  "object",
  "embed",
  "base",
  "form",
  "template",
  "link",
  "meta",
  // <style> 必须禁用:净化后的内容通过 v-html 进入 light DOM,文档内的
  // style 规则会作用于整个应用页面,而不仅仅是我们这一块纸张容器。
  // Word 的关键排版以内联 style 属性为主,仍在保留。
  "style",
];

const FORBID_ATTR = ["action", "formaction", "srcdoc"];

export function sanitizeWordExportedHtml(html: string): string {
  const purifier = createDOMPurify(window);
  if (!purifier.isSupported) {
    // 净化器不可用时按纯文本回退,确保不会渲染未经净化的标记。
    const escape = document.createElement("div");
    escape.textContent = html;
    return escape.innerHTML;
  }

  const fragment = purifier.sanitize(html, {
    RETURN_DOM_FRAGMENT: true,
    USE_PROFILES: { html: true },
    FORBID_TAGS,
    FORBID_ATTR,
  });

  const host = document.createElement("div");
  host.appendChild(fragment);
  return host.innerHTML;
}

// 判断 .doc/.dot 文件是否实为 HTML 导出。只看文件头,避免全量解码;
// 兼容 UTF-16 BOM 与前置 XML 声明的导出格式。
const HTML_SNIFF_LIMIT = 4096;

function unicodeEncoding(head: Uint8Array) {
  const [a, b, c] = head;
  if ((a === 0xff && b === 0xfe) || (a === 0x3c && b === 0)) return "utf-16le";
  if ((a === 0xfe && b === 0xff) || (a === 0 && b === 0x3c)) return "utf-16be";
  if (a === 0xef && b === 0xbb && c === 0xbf) return "utf-8";
}

function documentHead(buffer: ArrayBuffer) {
  return new Uint8Array(
    buffer,
    0,
    Math.min(buffer.byteLength, HTML_SNIFF_LIMIT)
  );
}

export function looksLikeHtmlDocument(buffer: ArrayBuffer): boolean {
  if (buffer.byteLength < 4) {
    return false;
  }

  const head = documentHead(buffer);
  const text = new TextDecoder(unicodeEncoding(head)).decode(head).trimStart();

  return (
    /^<!doctype\s+html[\s>]/i.test(text) ||
    /^<html[\s>]/i.test(text) ||
    (/^<\?xml\b/i.test(text) && /<html[\s>]/i.test(text))
  );
}

export function decodeDocumentText(buffer: ArrayBuffer): string {
  const head = documentHead(buffer);
  const encoding = unicodeEncoding(head);
  if (encoding) return new TextDecoder(encoding).decode(buffer);

  // Word/WPS 旧版网页导出常用 GB2312 或 GBK，编码声明可能在 content 属性中。
  const meta = /<meta\b[^>]*?\bcharset\s*=\s*["']?([\w.-]+)/i.exec(
    new TextDecoder().decode(head)
  );
  let decoder: TextDecoder;
  try {
    decoder = new TextDecoder(meta?.[1]);
  } catch {
    decoder = new TextDecoder();
  }
  return decoder.decode(buffer);
}
