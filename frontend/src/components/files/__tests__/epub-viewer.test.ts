import { effectScope, nextTick } from "vue";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import EpubViewer from "@/components/files/EpubViewer.vue";

const { user, beforeUnmount, stored } = vi.hoisted(() => ({
  user: { id: 1, teamID: 2 },
  beforeUnmount: vi.fn(),
  stored: new Map<string, string>(),
}));
vi.mock("vue", async (importOriginal) => ({
  ...(await importOriginal<typeof import("vue")>()),
  onBeforeUnmount: beforeUnmount,
  useSSRContext: () => ({ modules: new Set() }),
}));
vi.mock("@vueuse/core", async (importOriginal) => {
  const { useStorage } = await importOriginal<typeof import("@vueuse/core")>();
  const memory = {
    getItem: (key: string) => stored.get(key) ?? null,
    setItem: (key: string, value: string) => stored.set(key, value),
    removeItem: (key: string) => stored.delete(key),
  };
  return {
    useStorage: (key: string, value: any, _: unknown, options: object) =>
      useStorage(key, value, memory, {
        ...options,
        listenToStorageChanges: false,
      }),
  };
});
vi.mock("@/stores/auth", () => ({ useAuthStore: () => ({ user }) }));
vi.mock("@/utils/theme", () => ({ getTheme: () => "dark" }));
vi.mock("vue-reader", () => ({ VueReader: {} }));

let scope: ReturnType<typeof effectScope>;
beforeEach(() => {
  scope = effectScope();
  vi.clearAllMocks();
  vi.stubGlobal("window", { location: new URL("https://example.org/") });
  stored.clear();
  user.id = 1;
  user.teamID = 2;
});
afterEach(() => {
  scope.stop();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});
function open(url = "/api/raw/book.epub") {
  return scope.run(() =>
    (EpubViewer as any).setup({ url }, { expose: vi.fn() })
  );
}

it("restores progress only for the original user, team and book without saving query parameters", async () => {
  const page = open("/api/raw/book.epub?inline=true");
  page.locationChange("epubcfi(/6/4!/4)");
  page.changeSize(130);
  await nextTick();
  expect(open("/api/raw/other.epub").location.value).toBeFalsy();
  user.id = 3;
  expect(open().location.value).toBeFalsy();
  user.id = 1;
  user.teamID = 4;
  expect(open().location.value).toBeFalsy();
  user.teamID = 2;
  const restored = open();
  expect(restored.location.value).toBe("epubcfi(/6/4!/4)");
  expect(restored.size.value).toBe(130);
  expect([...stored.keys()].join()).not.toContain("?inline");
});

it("aborts a pending book request on close", async () => {
  const fetchBook = vi.fn().mockResolvedValue(new Response("test"));
  vi.stubGlobal("fetch", fetchBook);
  const page = open();
  const pending = page.epubInitOptions.requestMethod("/api/raw/book.epub");
  beforeUnmount.mock.calls[0][0]();
  expect(fetchBook.mock.calls[0][1].signal.aborted).toBe(true);
  await expect(pending).rejects.toMatchObject({ name: "AbortError" });
  expect(page.failed.value).toBe(false);
});

it("declines an oversized book before consuming its body", async () => {
  const res = new Response("test", {
    headers: { "Content-Length": String(100 * 1024 * 1024 + 1) },
  });
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(res));
  const page = open();
  await expect(
    page.epubInitOptions.requestMethod("/api/raw/book.epub")
  ).rejects.toThrow();
  expect(res.bodyUsed).toBe(false);
  expect(page.resourceLimit.value).toBe(true);
  expect(page.controller.signal.aborted).toBe(true);
});

it("releases original and rewritten EPUB resources once on a display failure", () => {
  const revoke = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
  const rendition = {
    book: {
      archive: {
        urlCache: {
          "/picture.jpg": "blob:picture",
          "/style.css": "blob:style",
        },
      },
      resources: { replacementUrls: ["blob:picture", "blob:rewritten"] },
    },
    themes: {
      override: vi.fn(),
      registerRules: vi.fn(),
      fontSize: vi.fn(),
      select: vi.fn(),
    },
    on: vi.fn(),
    off: vi.fn(),
  };
  const page = open();
  page.getRendition(rendition);
  page.changeSize(130);
  expect(rendition.themes.fontSize).toHaveBeenLastCalledWith("130%");
  rendition.on.mock.calls[0][1]();
  expect(page.failed.value).toBe(true);
  beforeUnmount.mock.calls[0][0]();
  expect(rendition.off).toHaveBeenCalledWith(
    "displayError",
    expect.any(Function)
  );
  expect(revoke.mock.calls.flat().sort()).toEqual([
    "blob:picture",
    "blob:rewritten",
    "blob:style",
  ]);
});
