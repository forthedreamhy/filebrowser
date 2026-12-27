<template>
  <div class="epub-reader">
    <div v-if="failed" class="info" role="status">
      {{
        $t(resourceLimit ? "files.previewResourceLimit" : "files.previewFailed")
      }}
    </div>
    <vue-reader
      v-else
      :location="location || 0"
      :url="url"
      :get-rendition="getRendition"
      :epub-init-options="epubInitOptions"
      @update:location="locationChange"
    >
      <template #loadingView>
        <div class="reader-message" role="status">
          {{ $t("files.loading") }}
        </div>
      </template>
      <template #errorView>
        <div class="reader-message" role="status">
          {{ $t("files.previewFailed") }}
        </div>
      </template>
    </vue-reader>
    <div v-if="!failed" class="size">
      <button
        @click="changeSize(Math.max(100, size - 10))"
        class="reader-button"
        :aria-label="$t('buttons.decreaseFontSize')"
        :disabled="size <= 100"
      >
        <i class="material-icons">remove</i>
      </button>
      <button
        @click="changeSize(Math.min(150, size + 10))"
        class="reader-button"
        :aria-label="$t('buttons.increaseFontSize')"
        :disabled="size >= 150"
      >
        <i class="material-icons">add</i>
      </button>
      <span>{{ size }}%</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useStorage } from "@vueuse/core";
import { onBeforeUnmount, ref } from "vue";
import { VueReader } from "vue-reader";
import type { Rendition } from "epubjs";
import { useAuthStore } from "@/stores/auth";
import { getTheme } from "@/utils/theme";
import { epubLimitMB, readPreviewBody } from "@/utils/previewBuffer";
import { checkArchiveContents } from "@/utils/archiveLimits";

const props = defineProps<{ url: string }>();
const { user } = useAuthStore();
const path = new URL(props.url, window.location.origin).pathname;
const location = useStorage(
  `book-progress:${user?.id ?? 0}:${user?.teamID ?? 0}:${path}`,
  "",
  undefined,
  { writeDefaults: false }
);
const size = useStorage("book-size", 120);
const failed = ref(false);
const resourceLimit = ref(false);
const controller = new AbortController();
const rejectSize = () => {
  resourceLimit.value = true;
  throw new Error("EPUB preview limit exceeded");
};
const epubInitOptions = {
  openAs: "epub",
  async requestMethod(url: string) {
    const { signal } = controller;
    try {
      const response = await fetch(url, { mode: "same-origin", signal });
      if (response.status !== 200) throw new Error("Unable to load EPUB");
      const buffer = await readPreviewBody(response, signal, (size) => {
        if (size > epubLimitMB * 1024 * 1024) rejectSize();
      });
      if (!(await checkArchiveContents(buffer, signal))) rejectSize();
      return buffer;
    } catch (error) {
      if (!signal.aborted) onDisplayError();
      throw error;
    }
  },
};

const locationChange = (cfi: string) => {
  if (!controller.signal.aborted) location.value = cfi;
};
let rendition: Rendition | null = null;
const onDisplayError = () => {
  failed.value = true;
  releaseBook();
};

const releaseBook = () => {
  controller.abort();
  if (!rendition) return;
  rendition.off("displayError", onDisplayError);
  // VueReader destroys the book. epub.js 0.3 revokes archive keys instead
  // of their blob URLs and drops rewritten CSS URLs without revoking them.
  const { archive, resources } = rendition.book as Rendition["book"] & {
    archive: { urlCache?: Record<string, string> };
    resources: { replacementUrls?: string[] };
  };
  const urls = new Set([
    ...Object.values(archive?.urlCache ?? {}),
    ...(resources?.replacementUrls ?? []),
  ]);
  for (const url of urls) {
    if (url?.startsWith("blob:")) URL.revokeObjectURL(url);
  }
  rendition = null;
};
onBeforeUnmount(releaseBook);

const changeSize = (val: number) => {
  size.value = val;
  rendition?.themes.fontSize(`${val}%`);
};

const getRendition = (_rendition: Rendition) => {
  if (controller.signal.aborted) return;
  rendition = _rendition;
  rendition.on("displayError", onDisplayError);
  switch (getTheme()) {
    case "dark": {
      rendition.themes.override("color", "rgba(255, 255, 255, 0.6)");
      break;
    }
    case "light": {
      rendition.themes.override("color", "rgb(111, 111, 111)");
      break;
    }
  }
  rendition.themes.registerRules("h2Transparent", {
    "h1,h2,h3,h4": {
      "background-color": "transparent !important",
    },
  });
  rendition.themes.fontSize(`${size.value}%`);
  rendition.themes.select("h2Transparent");
  rendition.themes.override("background-color", "transparent", true);
};
</script>

<style scoped>
.reader-message {
  position: absolute;
  inset: 0;
  display: grid;
  place-items: center;
  color: var(--textSecondary);
}
</style>
