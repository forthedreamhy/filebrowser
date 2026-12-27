<template>
  <div class="markdown-viewer preview-viewer">
    <div v-if="loadError" class="preview-load-error">
      <i class="material-icons">error_outline</i>
      <span>{{ loadError }}</span>
    </div>
    <div v-else class="markdown-body" :data-theme="theme" v-html="html"></div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { Marked } from "marked";
import markedKatex from "marked-katex-extension";
import DOMPurify from "dompurify";

import { useFileStore } from "@/stores/file";
import { getTheme } from "@/utils/theme";

const fileStore = useFileStore();

const katexOptions = {
  output: "mathml" as const,
  throwOnError: false,
};
// 使用独立实例，避免污染全局 marked 配置。
const marked = new Marked();
marked.use(markedKatex(katexOptions));

const html = ref("");
const loadError = ref("");

const theme = computed(() => (getTheme() === "dark" ? "dark" : "light"));

// Async parse may resolve out of order when navigating quickly between files;
// only the latest render may touch the output refs.
let renderSeq = 0;

const render = async () => {
  const seq = ++renderSeq;
  const source = fileStore.req?.content ?? "";
  loadError.value = "";

  if (!source) {
    html.value = "";
    return;
  }

  try {
    const parsed = await marked.parse(source);
    if (seq !== renderSeq) {
      return;
    }
    // Markdown shares the app's DOM. Keep document styles and forms out of it.
    html.value = DOMPurify.sanitize(parsed, {
      FORBID_TAGS: ["style", "form", "link", "base", "meta"],
    });
  } catch (e: any) {
    if (seq !== renderSeq) {
      return;
    }
    loadError.value = e?.message || "Failed to render markdown";
    html.value = "";
  }
};

watch(() => fileStore.req?.content, render, { immediate: true });
</script>

<!-- Rendered markdown lives in light DOM, so style it with an unscoped block.
     Shared viewer chrome (layout, error state, scrollbars) comes from
     styles.css. -->
<style>
.markdown-viewer.preview-viewer {
  position: absolute;
  inset: 4rem 0 0;
  height: auto;
  padding: 0;
  background: var(--surfacePrimary);
  color: var(--textSecondary);
  contain: paint;
}

.markdown-viewer .markdown-body {
  max-width: 56rem;
  margin-inline: auto;
  padding: 1.5em clamp(1em, 5vw, 3em);
  font-size: 16px;
  line-height: 1.75;
  word-wrap: break-word;
}

.markdown-viewer .markdown-body h1,
.markdown-viewer .markdown-body h2,
.markdown-viewer .markdown-body h3,
.markdown-viewer .markdown-body h4,
.markdown-viewer .markdown-body h5,
.markdown-viewer .markdown-body h6 {
  margin-top: 1em;
  margin-bottom: 0.5em;
  font-weight: 600;
  line-height: 1.25;
  color: var(--textSecondary);
}

.markdown-viewer .markdown-body p {
  margin-top: 0;
  margin-bottom: 1em;
}

.markdown-viewer .markdown-body a {
  color: var(--accent-text);
  text-decoration: none;
}

.markdown-viewer .markdown-body a:hover {
  text-decoration: underline;
}

.markdown-viewer .markdown-body code {
  padding: 0.2em 0.4em;
  font-family:
    ui-monospace, SFMono-Regular, "SF Mono", Menlo, Consolas, monospace;
  font-size: 0.9em;
  background: rgba(128, 128, 128, 0.15);
  border-radius: 4px;
}

.markdown-viewer .markdown-body pre {
  padding: 1em;
  overflow: auto;
  background: rgba(128, 128, 128, 0.12);
  border-radius: 6px;
}

.markdown-viewer .markdown-body pre code {
  padding: 0;
  background: transparent;
}

.markdown-viewer .markdown-body blockquote {
  margin: 0 0 1em;
  padding: 0 1em;
  color: rgba(128, 128, 128, 0.9);
  border-left: 4px solid rgba(128, 128, 128, 0.4);
}

.markdown-viewer .markdown-body ul,
.markdown-viewer .markdown-body ol {
  margin-top: 0;
  margin-bottom: 1em;
  padding-left: 2em;
}

.markdown-viewer .markdown-body table {
  width: 100%;
  max-width: 100%;
  margin-bottom: 1em;
  border-collapse: collapse;
}

.markdown-viewer .markdown-body th,
.markdown-viewer .markdown-body td {
  padding: 0.5em 1em;
  border: 1px solid rgba(128, 128, 128, 0.3);
}

.markdown-viewer .markdown-body th {
  background: rgba(128, 128, 128, 0.12);
}

.markdown-viewer .markdown-body img {
  max-width: 100%;
  height: auto;
}

.markdown-viewer .markdown-body hr {
  height: 1px;
  margin: 1.5em 0;
  background: rgba(128, 128, 128, 0.4);
  border: none;
}
</style>
