import { effectScope, nextTick, reactive } from "vue";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import UTIF from "utif";
import ExtendedImage from "@/components/files/ExtendedImage.vue";
import VideoPlayer from "@/components/files/VideoPlayer.vue";

const { mounted, beforeUnmount, videojs, dispose } = vi.hoisted(() => ({
  mounted: vi.fn(),
  beforeUnmount: vi.fn(),
  videojs: vi.fn(),
  dispose: vi.fn(),
}));
vi.mock("vue", async (importOriginal) => ({
  ...(await importOriginal<typeof import("vue")>()),
  onMounted: mounted,
  onBeforeUnmount: beforeUnmount,
  useSSRContext: () => ({ modules: new Set() }),
}));
vi.mock("video.js", () => ({
  default: Object.assign(videojs, {
    addLanguage: vi.fn(),
    obj: { merge: Object.assign },
  }),
}));
vi.mock("videojs-hotkeys", () => ({}));
vi.mock("videojs-mobile-ui", () => ({}));

let effects: ReturnType<typeof effectScope>;
beforeEach(() => {
  effects = effectScope();
  vi.clearAllMocks();
  const location = new URL("https://example.org/files/photo.tif");
  const events = { addEventListener: vi.fn(), removeEventListener: vi.fn() };
  vi.stubGlobal("window", { ...events, location, setTimeout, clearTimeout });
  vi.stubGlobal("document", {
    ...events,
    location,
    documentElement: { lang: "en" },
  });
  vi.stubGlobal("getComputedStyle", () => ({
    width: "640px",
    height: "480px",
  }));
  videojs.mockReturnValue({ mobileUi: vi.fn(), dispose });
});
afterEach(() => {
  effects.stop();
  vi.unstubAllGlobals();
});

function mountImage(src: string) {
  const props = reactive({ src, classList: [] });
  const page = effects.run(() =>
    (ExtendedImage as any).setup(props, { expose: vi.fn() })
  );
  page.container.value = { clientWidth: 640, clientHeight: 480 };
  page.imgex.value = {
    style: {},
    removeAttribute: vi.fn(),
    clientWidth: 320,
    clientHeight: 240,
    naturalWidth: 320,
    naturalHeight: 240,
    offsetWidth: 320,
    offsetHeight: 240,
  };
  mounted.mock.calls[0][0]();
  return { page, props, img: page.imgex.value };
}

it("centers a new image after dragging its predecessor and resizing", async () => {
  document.location.pathname = "/files/a.jpg";
  const { page, props, img } = mountImage("/a.jpg");
  page.onLoad();
  page.doMove(30, 20);
  props.src = "/%E5%9B%BE.jpg?inline=true&key=42";
  await nextTick();
  page.onLoad();
  page.onResize();
  expect(img.style.left).toBe("160px");
  expect(img.style.top).toBe("120px");
  expect(img.alt).toBe("图.jpg");
  beforeUnmount.mock.calls[0][0]();
});

function mockRequests() {
  const send = vi.fn();
  vi.stubGlobal(
    "XMLHttpRequest",
    class {
      abort = vi.fn();
      open = vi.fn();
      send = send;
    }
  );
  return send.mock.contexts;
}

it("reports the image resource limit only for a rejected transfer", async () => {
  const { page, props } = mountImage("/large.png");
  Object.assign(window, {
    performance: {
      getEntriesByName: (url: string) => [
        { responseStatus: url === "/large.png" ? 413 : 404 },
      ],
    },
  });
  page.onError();
  expect(page.resourceLimit.value).toBe(true);
  props.src = "/missing.png";
  await nextTick();
  page.onError();
  expect(page.resourceLimit.value).toBe(false);
  beforeUnmount.mock.calls[0][0]();
});

it("cancels TIFF reads on switch and close without retaining the image", async () => {
  const requests = mockRequests();
  const { props } = mountImage("/photo.tif");
  props.src = "/other.tiff";
  await nextTick();
  beforeUnmount.mock.calls[0][0]();
  expect(requests).toHaveLength(2);
  for (const request of requests) expect(request.abort).toHaveBeenCalledOnce();
  expect(UTIF._xhrs).toHaveLength(0);
  expect(UTIF._imgs).toHaveLength(0);
});

it("stops oversized TIFF downloads and skips their decoder", () => {
  const requests = mockRequests();
  const { page } = mountImage("/large.tif");
  const xhr = requests[0];
  xhr.onprogress({ loaded: 50 * 1024 * 1024 + 1 });
  expect(xhr.abort).toHaveBeenCalledOnce();
  expect(page.resourceLimit.value).toBe(true);
  beforeUnmount.mock.calls[0][0]();
});

it("checks the selected TIFF page dimensions before rasterizing", () => {
  const requests = mockRequests();
  const { page } = mountImage("/large.tif");
  const xhr = requests[0];
  xhr.status = 200;
  xhr.response = UTIF.encodeImage([1, 2, 3, 255], 1, 1);
  const decode = vi
    .spyOn(UTIF, "decode")
    .mockReturnValue([{ t256: [8000], t257: [6000] }]);
  const raster = vi.spyOn(UTIF, "decodeImage").mockImplementation(() => {
    throw new Error("unexpected raster");
  });
  try {
    xhr.onload({ target: xhr });
    expect(raster).not.toHaveBeenCalled();
    expect(page.resourceLimit.value).toBe(true);
  } finally {
    decode.mockRestore();
    raster.mockRestore();
    beforeUnmount.mock.calls[0][0]();
  }
});

it("releases a failed TIFF decoder and recovers on the next picture", async () => {
  const requests = mockRequests();
  const { page, props, img } = mountImage("/photo.tif");
  const xhr = requests[0];
  xhr.status = 200;
  xhr.response = new ArrayBuffer(0);
  xhr.onload({ target: xhr });
  expect(page.failed.value).toBe(true);
  expect(UTIF._xhrs).toHaveLength(0);
  expect(UTIF._imgs).toHaveLength(0);
  props.src = "/next.jpg";
  await nextTick();
  expect(page.failed.value).toBe(false);
  expect(img.src).toBe("/next.jpg");
  beforeUnmount.mock.calls[0][0]();
});

it("decodes only the active TIFF after switching files", async () => {
  const requests = mockRequests();
  const { props, img } = mountImage("/a.tiff");
  props.src = "/b.tiff";
  await nextTick();
  const pixel = new Uint8ClampedArray(4);
  Object.assign(document, {
    createElement: () => ({
      getContext: () => ({
        createImageData: () => ({ data: pixel }),
        putImageData: vi.fn(),
      }),
      toDataURL: () => "data:image/png;base64,",
    }),
  });
  img.setAttribute = vi.fn();
  for (const index of [1, 0]) {
    const xhr = requests[index];
    xhr.status = 200;
    xhr.response = UTIF.encodeImage([index, 20, 30, 255], 1, 1);
    xhr.onload({ target: xhr });
  }
  expect(img.setAttribute).toHaveBeenCalledOnce();
  expect(Array.from(pixel)).toEqual([1, 20, 30, 255]);
  beforeUnmount.mock.calls[0][0]();
});

function mountVideo(subtitles: string[] = []) {
  const page = effects.run(() =>
    (VideoPlayer as any).setup(
      { source: "/clip.MKV?inline=true", options: {}, subtitles },
      { expose: vi.fn() }
    )
  );
  const pack = Promise.withResolvers<unknown>();
  page.languageImports.en = () => pack.promise;
  page.videoPlayer.value = {};
  mounted.mock.calls[0][0]();
  return { page, pack };
}

it("passes subtitle tracks to the player with just the first selected", async () => {
  const subtitles = ["/clip.ZH.SRT", "/clip.en.vtt"];
  const { pack } = mountVideo(subtitles);
  pack.resolve({ default: {} });
  await nextTick();
  expect(videojs.mock.calls[0][1].tracks).toEqual([
    { kind: "subtitles", src: subtitles[0], label: "clip.ZH", default: true },
    { kind: "subtitles", src: subtitles[1], label: "clip.en", default: false },
  ]);
  beforeUnmount.mock.calls[0][0]();
});

it("does not start a player when the language import finishes after close", async () => {
  const { page, pack } = mountVideo();
  await nextTick();
  beforeUnmount.mock.calls[0][0]();
  page.videoPlayer.value = null;
  pack.resolve({ default: {} });
  await nextTick();
  expect(videojs).not.toHaveBeenCalled();
});

it("keeps playback available without a language pack and disposes the player", async () => {
  const { page, pack } = mountVideo();
  await nextTick();
  pack.reject(new Error("language unavailable"));
  await nextTick();
  expect(videojs).toHaveBeenCalledOnce();
  expect(videojs.mock.calls[0][1].sources).toEqual([
    { src: "/clip.MKV?inline=true", type: "video/mp4" },
  ]);
  expect(page.subLabel("/clip.%E4%B8%AD%E6%96%87.srt?inline=true")).toBe(
    "clip.中文"
  );
  beforeUnmount.mock.calls[0][0]();
  expect(dispose).toHaveBeenCalledOnce();
});
