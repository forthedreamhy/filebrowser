<template>
  <div class="presentation-viewer preview-viewer">
    <div v-if="loadError" class="preview-load-error">
      <i class="material-icons">error_outline</i>
      <span>{{ loadError }}</span>
    </div>
    <FileViewer
      v-else-if="file !== null"
      :file="file"
      :name="name"
      :options="options"
    />
    <div v-else class="loading delayed">
      <div class="spinner">
        <div class="bounce1"></div>
        <div class="bounce2"></div>
        <div class="bounce3"></div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from "vue";
import { FileViewer } from "@file-viewer/vue3";
import "@file-viewer/vue3/dist/file-viewer3.css";
import presentationRenderer from "@file-viewer/renderer-presentation";

import type { FileViewerOptions } from "@file-viewer/vue3";
import { useFileViewerBuffer } from "@/composables/useFileViewerBuffer";
import { getTheme } from "@/utils/theme";
import { useI18n } from "vue-i18n";

const { locale } = useI18n();
const { file, loadError, name } = useFileViewerBuffer();

// 由插件按文件格式加载 PPT 或 PPTX 引擎。
const renderers = presentationRenderer as FileViewerOptions["renderers"];

const options = computed<FileViewerOptions>(() => ({
  rendererMode: "replace",
  renderers,
  // 不将幻灯片图像留在同源账号共享的 IndexedDB 中。
  presentation: { pptCache: false },
  theme: getTheme() === "dark" ? "dark" : "light",
  locale: locale.value === "zh-cn" ? "zh-CN" : "en-US",
  // Keep each slide inside the viewport to avoid stacked/overlapping pages.
  fit: "contain",
  // Render into the light DOM so we can override the scrollbar styling.
  styleIsolation: "none",
}));
</script>
