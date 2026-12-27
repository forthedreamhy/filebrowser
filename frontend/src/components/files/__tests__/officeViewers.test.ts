import { expect, it, vi } from "vitest";
import { ref } from "vue";
import ArchiveViewer from "@/components/files/ArchiveViewer.vue";
import PresentationViewer from "@/components/files/PresentationViewer.vue";
import SpreadsheetViewer from "@/components/files/SpreadsheetViewer.vue";
import WordViewer from "@/components/files/WordViewer.vue";
import * as wordHtml from "@/utils/wordExportedHtml";

const file = ref<ArrayBuffer | null>(null);
vi.mock("@/utils/constants", () => ({ staticURL: "/static" }));
vi.mock("@/utils/theme", () => ({ getTheme: () => "light" }));
vi.mock("@/composables/useFileViewerBuffer", () => ({
  useFileViewerBuffer: () => ({ file }),
}));
vi.mock("@file-viewer/vue3", () => ({ FileViewer: {} }));
vi.mock("vue-i18n", () => ({
  useI18n: () => ({ locale: { value: "zh-cn" }, t: (key: string) => key }),
}));
vi.mock("vue", async (importOriginal) => ({
  ...(await importOriginal<typeof import("vue")>()),
  onMounted: vi.fn(),
  onUnmounted: vi.fn(),
  useSSRContext: () => ({ modules: new Set() }),
}));

function setup(component: any) {
  return component.setup({}, { expose: vi.fn() });
}

it("keeps extracted files and PPT frames out of the shared persistent cache", () => {
  const archive = setup(ArchiveViewer).options.value;
  expect(archive.archive.cache).toBe(false);
  expect(archive.presentation.pptCache).toBe(false);
  expect(setup(PresentationViewer).options.value.presentation.pptCache).toBe(
    false
  );
});

it("applies smaller budgets to extracted files before the archive renderer loads them", () => {
  const { archive } = setup(ArchiveViewer).options.value;
  expect(archive.maxArchiveSize).toBe(50 * 1024 * 1024);
  expect(archive.maxEntryPreviewSize).toBe(32 * 1024 * 1024);
});

it("blocks a third archive and oversized nested Office data before dispatch", async () => {
  const { renderers } = setup(ArchiveViewer).options.value;
  const nested = renderers.find((plugin: { id: string }) =>
    plugin.id.endsWith("-archive")
  );
  const sheet = renderers.find((plugin: { id: string }) =>
    plugin.id.endsWith("-spreadsheet")
  );
  const grandparent = { closest: () => ({}) };
  const inner = { closest: () => ({ parentElement: grandparent }) };
  await expect(
    nested.handlers[0].handler(new ArrayBuffer(1), inner)
  ).rejects.toThrow("files.previewResourceLimit");
  await expect(
    sheet.handlers[0].handler({ byteLength: 32 * 1024 * 1024 + 1 }, inner)
  ).rejects.toThrow("files.previewResourceLimit");
});

it("keeps both legacy and modern slide formats available", () => {
  const { renderers } = setup(PresentationViewer).options.value;
  const formats = renderers.definitions.flatMap(
    (definition: { extensions: string[] }) => definition.extensions
  );
  expect(formats).toEqual(
    expect.arrayContaining(["ppt", "pot", "pptx", "ppsx"])
  );
});

it("uses the packaged spreadsheet worker directly and inside archives", () => {
  for (const component of [SpreadsheetViewer, ArchiveViewer]) {
    const { spreadsheet } = setup(component).options.value;
    expect(spreadsheet.workerUrl).toContain("sheet.worker");
    expect(spreadsheet.workerUrl).not.toMatch(/^https?:/);
    expect(spreadsheet.worker ?? "auto").toBe("auto");
  }
});

it("keeps a failed Word HTML export out of the binary parser and recovers on switch", () => {
  const sanitize = vi
    .spyOn(wordHtml, "sanitizeWordExportedHtml")
    .mockImplementationOnce(() => {
      throw new Error("parse failed");
    })
    .mockReturnValueOnce("第二份");
  try {
    const { htmlDocHtml } = setup(WordViewer);
    file.value = new TextEncoder().encode("<html>第一份</html>").buffer;
    expect(htmlDocHtml.value).toBe("");
    file.value = new TextEncoder().encode("<html>第二份</html>").buffer;
    expect(htmlDocHtml.value).toBe("第二份");
    file.value = new Uint8Array([0xd0, 0xcf, 0x11, 0xe0]).buffer;
    expect(htmlDocHtml.value).toBeNull();
    expect(sanitize).toHaveBeenCalledTimes(2);
  } finally {
    sanitize.mockRestore();
    file.value = null;
  }
});
