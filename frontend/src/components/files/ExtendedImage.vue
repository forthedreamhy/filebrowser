<template>
  <div
    class="image-ex-container"
    ref="container"
    @touchstart="touchStart"
    @touchmove="touchMove"
    @dblclick="zoomAuto"
    @mousedown="mousedownStart"
    @mousemove="mouseMove"
    @mouseup="mouseUp"
    @wheel="wheelMove"
  >
    <img
      class="image-ex-img"
      :class="{ 'image-ex-img-ready': imageLoaded }"
      ref="imgex"
      @load="onLoad"
      @error="onError"
    />
    <div v-if="failed" class="info" role="status">
      {{ $t(resourceLimit ? "files.previewResourceLimit" : "files.noPreview") }}
    </div>
  </div>
</template>
<script setup lang="ts">
import { throttle } from "lodash-es";
import UTIF from "utif";
import { imageLimitBytes } from "@/utils/preview";
import { onBeforeUnmount, onMounted, ref, watch } from "vue";

interface IProps {
  src: string;
  moveDisabledTime?: number;
  classList?: any[];
  zoomStep?: number;
}

const props = withDefaults(defineProps<IProps>(), {
  moveDisabledTime: () => 200,
  classList: () => [],
  zoomStep: () => 0.25,
});

const scale = ref<number>(1);
const lastX = ref<number | null>(null);
const lastY = ref<number | null>(null);
const inDrag = ref<boolean>(false);
const touches = ref<number>(0);
const lastTouchDistance = ref<number | null>(0);
const moveDisabled = ref<boolean>(false);
let disabledTimer: number | undefined;
let tapTimer: number | undefined;
let request: XMLHttpRequest | undefined;
const imageLoaded = ref<boolean>(false);
const failed = ref(false);
const resourceLimit = ref(false);
const position = ref<{
  center: { x: number; y: number };
  relative: { x: number; y: number };
}>({
  center: { x: 0, y: 0 },
  relative: { x: 0, y: 0 },
});
const maxScale = ref<number>(4);
const minScale = ref<number>(0.25);

// Refs
const imgex = ref<HTMLImageElement | null>(null);
const container = ref<HTMLDivElement | null>(null);

onMounted(() => {
  loadImage();

  props.classList.forEach((className) =>
    container.value !== null ? container.value.classList.add(className) : ""
  );

  if (container.value === null) {
    return;
  }

  // set width and height if they are zero
  if (getComputedStyle(container.value).width === "0px") {
    container.value.style.width = "100%";
  }
  if (getComputedStyle(container.value).height === "0px") {
    container.value.style.height = "100%";
  }

  window.addEventListener("resize", onResize);
  document.addEventListener("mouseup", onMouseUp);
});

onBeforeUnmount(() => {
  cancelPending();
  imgex.value?.removeAttribute("src");
  window.removeEventListener("resize", onResize);
  document.removeEventListener("mouseup", onMouseUp);
});

const cancelPending = () => {
  request?.abort();
  request = undefined;
  onResize.cancel();
  clearTimeout(disabledTimer);
  clearTimeout(tapTimer);
};

const onError = () => {
  // An <img> error has no HTTP status. Same-origin resource timing can
  // distinguish a rejected image from a broken or unsupported one.
  const transfers = window.performance?.getEntriesByName(
    props.src,
    "resource"
  ) as PerformanceResourceTiming[] | undefined;
  if (transfers?.at(-1)?.responseStatus === 413) resourceLimit.value = true;
  imageLoaded.value = false;
  failed.value = true;
};

const limitReached = () => {
  resourceLimit.value = true;
  onError();
};

const loadImage = () => {
  cancelPending();
  const img = imgex.value;
  if (!img) return;
  imageLoaded.value = false;
  failed.value = false;
  resourceLimit.value = false;
  position.value.relative = { x: 0, y: 0 };
  inDrag.value = moveDisabled.value = false;
  touches.value = 0;
  scale.value = 1;
  setZoom();

  img.alt = decodeURIComponent(
    props.src.split("?")[0].split("/").pop() || "preview"
  );
  if (!/\.(tiff?|dng|cr2|nef)$/i.test(img.alt)) {
    img.src = props.src;
    return;
  }

  img.removeAttribute("src");
  const xhr = new XMLHttpRequest();
  request = xhr;
  xhr.open("GET", props.src);
  xhr.responseType = "arraybuffer";
  xhr.onprogress = ({ loaded, total }) => {
    if (request === xhr && Math.max(loaded, total || 0) > imageLimitBytes) {
      request = undefined;
      xhr.abort();
      limitReached();
    }
  };
  xhr.onerror = () => {
    if (request !== xhr) return;
    request = undefined;
    onError();
  };
  xhr.onload = () => {
    if (request !== xhr) return;
    request = undefined;
    if (xhr.status === 413 || xhr.response?.byteLength > imageLimitBytes)
      return limitReached();
    if (xhr.status !== 200) return onError();
    try {
      // UTIF's automatic loader allocates a full raster immediately. Select
      // the same largest colour page, checking its metadata before decoding.
      const pages = UTIF.decode(xhr.response);
      const candidates = pages.concat(pages[0].subIFD ?? []);
      let page = pages[0];
      let largest = 0;
      for (const candidate of candidates) {
        if (!(candidate.t258?.length >= 3)) continue;
        const area = candidate.t256?.[0] * candidate.t257?.[0];
        if (area > largest) {
          largest = area;
          page = candidate;
        }
      }
      const width = page.t256[0],
        height = page.t257[0];
      const tileWidth = page.t322?.[0] ?? width,
        tileHeight = page.t323?.[0] ?? height;
      const channels = page.t258?.length ?? page.t277?.[0] ?? 1;
      if (
        ![width, height, tileWidth, tileHeight].every(
          (n) => Number.isInteger(n) && n > 0 && n <= 10000
        ) ||
        width * height > 36_000_000 ||
        tileWidth * tileHeight > 36_000_000 ||
        channels > 8
      )
        return limitReached();
      UTIF.decodeImage(xhr.response, page, pages);
      const canvas = document.createElement("canvas");
      canvas.width = width;
      canvas.height = height;
      const context = canvas.getContext("2d")!;
      const pixels = context.createImageData(width, height);
      pixels.data.set(UTIF.toRGBA8(page));
      context.putImageData(pixels, 0, 0);
      img.setAttribute("src", canvas.toDataURL());
    } catch {
      onError();
    }
  };
  xhr.send();
};

watch(() => props.src, loadImage);

const onLoad = () => {
  imageLoaded.value = true;
  failed.value = false;

  if (imgex.value === null) {
    return;
  }

  setCenter();

  let realSize = imgex.value.naturalWidth;
  let displaySize = imgex.value.offsetWidth;

  // Image is in portrait orientation
  if (imgex.value.naturalHeight > imgex.value.naturalWidth) {
    realSize = imgex.value.naturalHeight;
    displaySize = imgex.value.offsetHeight;
  }

  // Scale needed to display the image on full size
  const fullScale = displaySize ? realSize / displaySize : 1;

  // Full size plus additional zoom
  maxScale.value = fullScale + 4;
};

const onMouseUp = () => {
  inDrag.value = false;
};

const onResize = throttle(function () {
  if (imageLoaded.value) {
    setCenter();
    doMove(position.value.relative.x, position.value.relative.y);
  }
}, 100);

const setCenter = () => {
  if (container.value === null || imgex.value === null) {
    return;
  }

  position.value.center.x = Math.floor(
    (container.value.clientWidth - imgex.value.clientWidth) / 2
  );
  position.value.center.y = Math.floor(
    (container.value.clientHeight - imgex.value.clientHeight) / 2
  );

  imgex.value.style.left = position.value.center.x + "px";
  imgex.value.style.top = position.value.center.y + "px";
};

const mousedownStart = (event: MouseEvent) => {
  if (event.button !== 0) return;
  lastX.value = null;
  lastY.value = null;
  inDrag.value = true;
  event.preventDefault();
};
const mouseMove = (event: MouseEvent) => {
  if (!inDrag.value) return;
  doMove(event.movementX, event.movementY);
  event.preventDefault();
};
const mouseUp = (event: Event) => {
  if (inDrag.value) {
    event.preventDefault();
  }
  inDrag.value = false;
};
const touchStart = (event: TouchEvent) => {
  lastX.value = null;
  lastY.value = null;
  lastTouchDistance.value = null;
  if (event.targetTouches.length < 2) {
    touches.value++;
    if (touches.value > 1) {
      zoomAuto(event);
    } else {
      tapTimer = window.setTimeout(() => {
        touches.value = 0;
      }, 300);
    }
  }
  event.preventDefault();
};

const zoomAuto = (event: Event) => {
  switch (scale.value) {
    case 1:
      scale.value = 2;
      break;
    case 2:
      scale.value = 4;
      break;
    default:
    case 4:
      scale.value = 1;
      position.value.relative = { x: 0, y: 0 };
      setCenter();
      break;
  }
  setZoom();
  event.preventDefault();
};

const touchMove = (event: TouchEvent) => {
  event.preventDefault();
  if (!imageLoaded.value) return;
  if (lastX.value === null) {
    lastX.value = event.targetTouches[0].pageX;
    lastY.value = event.targetTouches[0].pageY;
    return;
  }
  if (imgex.value === null) {
    return;
  }
  const step = imgex.value.width / 5;
  if (event.targetTouches.length === 2) {
    moveDisabled.value = true;
    clearTimeout(disabledTimer);
    disabledTimer = window.setTimeout(
      () => (moveDisabled.value = false),
      props.moveDisabledTime
    );

    const p1 = event.targetTouches[0];
    const p2 = event.targetTouches[1];
    const touchDistance = Math.sqrt(
      Math.pow(p2.pageX - p1.pageX, 2) + Math.pow(p2.pageY - p1.pageY, 2)
    );
    if (!lastTouchDistance.value) {
      lastTouchDistance.value = touchDistance;
      return;
    }
    scale.value += (touchDistance - lastTouchDistance.value) / step;
    lastTouchDistance.value = touchDistance;
    setZoom();
  } else if (event.targetTouches.length === 1) {
    if (moveDisabled.value) return;
    const x = event.targetTouches[0].pageX - (lastX.value ?? 0);
    const y = event.targetTouches[0].pageY - (lastY.value ?? 0);
    if (Math.abs(x) >= step && Math.abs(y) >= step) return;
    lastX.value = event.targetTouches[0].pageX;
    lastY.value = event.targetTouches[0].pageY;
    doMove(x, y);
  }
};

const doMove = (x: number, y: number) => {
  if (imgex.value === null) {
    return;
  }
  const style = imgex.value.style;

  const posX = pxStringToNumber(style.left) + x;
  const posY = pxStringToNumber(style.top) + y;

  style.left = posX + "px";
  style.top = posY + "px";

  position.value.relative.x = Math.abs(position.value.center.x - posX);
  position.value.relative.y = Math.abs(position.value.center.y - posY);

  if (posX < position.value.center.x) {
    position.value.relative.x = position.value.relative.x * -1;
  }

  if (posY < position.value.center.y) {
    position.value.relative.y = position.value.relative.y * -1;
  }
};
const wheelMove = (event: WheelEvent) => {
  scale.value += -Math.sign(event.deltaY) * props.zoomStep;
  setZoom();
};
const setZoom = () => {
  scale.value = scale.value < minScale.value ? minScale.value : scale.value;
  scale.value = scale.value > maxScale.value ? maxScale.value : scale.value;
  if (imgex.value !== null)
    imgex.value.style.transform = `scale(${scale.value})`;
};
const pxStringToNumber = (style: string) => {
  return +style.replace("px", "");
};
</script>
<style>
.image-ex-container {
  margin: auto;
  overflow: hidden;
  position: relative;
}

.image-ex-img {
  position: absolute;
  visibility: hidden;
}

.image-ex-img-ready {
  visibility: visible;
  transition: transform 0.1s ease;
}
</style>
