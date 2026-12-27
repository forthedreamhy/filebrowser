<template>
  <div
    id="previewer"
    @touchmove="onScroll"
    @wheel="onScroll"
    @mousemove="toggleNavigation"
    @touchstart="toggleNavigation"
  >
    <header-bar v-if="showHeader" transparent>
      <action icon="close" :label="$t('buttons.close')" @action="close()" />
      <title>{{ name }}</title>
      <action
        :disabled="layoutStore.loading"
        v-if="
          isResizeEnabled && !unavailable && fileStore.req?.type === 'image'
        "
        :icon="fullSize ? 'photo_size_select_large' : 'hd'"
        @action="toggleSize"
      />

      <template #actions>
        <action
          :disabled="layoutStore.loading"
          v-if="authStore.user?.perm.rename"
          icon="mode_edit"
          :label="$t('buttons.rename')"
          show="rename"
        />
        <action
          :disabled="layoutStore.loading"
          v-if="
            (isCsv || isMarkdown) && !unavailable && authStore.user?.perm.modify
          "
          icon="edit_note"
          :label="t('buttons.editAsText')"
          @action="editAsText"
        />
        <action
          :disabled="layoutStore.loading"
          v-if="authStore.user?.perm.delete"
          icon="delete"
          :label="$t('buttons.delete')"
          @action="deleteFile"
          id="delete-button"
        />
        <action
          :disabled="layoutStore.loading"
          v-if="authStore.user?.perm.download"
          icon="file_download"
          :label="$t('buttons.download')"
          @action="download"
        />
        <action
          :disabled="layoutStore.loading"
          v-if="
            ['image', 'audio', 'video'].includes(fileStore.req?.type || '') &&
            authStore.user?.perm.download
          "
          icon="open_in_new"
          :label="t('buttons.openDirect')"
          @action="openDirect"
        />
        <action
          :disabled="layoutStore.loading"
          icon="info"
          :label="$t('buttons.info')"
          show="info"
        />
      </template>
    </header-bar>

    <div class="loading delayed" v-if="layoutStore.loading">
      <div class="spinner">
        <div class="bounce1"></div>
        <div class="bounce2"></div>
        <div class="bounce3"></div>
      </div>
    </div>
    <template v-else>
      <div class="preview">
        <template v-if="!unavailable">
          <EpubViewer v-if="isEpub" :key="previewUrl" :url="previewUrl" />
          <CsvViewer v-else-if="isCsv" :content="csvContent" />
          <ExtendedImage
            v-else-if="fileStore.req?.type == 'image'"
            :src="previewUrl"
          />
          <audio
            v-else-if="fileStore.req?.type == 'audio'"
            ref="player"
            :src="previewUrl"
            controls
            :autoplay="autoPlay"
            @play="autoPlay = true"
          ></audio>
          <VideoPlayer
            v-else-if="fileStore.req?.type == 'video'"
            :key="previewUrl"
            ref="player"
            :source="previewUrl"
            :subtitles="subtitles"
            :options="videoOptions"
          >
          </VideoPlayer>
          <object
            v-else-if="isPdf"
            class="pdf"
            :key="previewUrl"
            :data="previewUrl"
            :aria-label="name"
          >
            <div class="info">
              <p>{{ t("files.noPreview") }}</p>
              <a
                class="button"
                :href="previewUrl"
                target="_blank"
                rel="noopener"
                >{{ t("buttons.openFile") }}</a
              >
            </div>
          </object>
          <PresentationViewer v-else-if="format?.kind === 'presentation'" />
          <WordViewer v-else-if="format?.kind === 'word'" />
          <SpreadsheetViewer v-else-if="format?.kind === 'spreadsheet'" />
          <ArchiveViewer v-else-if="format?.kind === 'archive'" />
          <MarkdownViewer v-else-if="isMarkdown" />
        </template>
        <div v-else class="info" role="status">
          <div class="title">
            <i class="material-icons">feedback</i>
            {{ unavailable }}
          </div>
          <div v-if="authStore.user?.perm.download">
            <a
              target="_blank"
              rel="noopener"
              :href="downloadUrl"
              class="button button--flat"
            >
              <div>
                <i class="material-icons">file_download</i
                >{{ $t("buttons.download") }}
              </div>
            </a>
            <a
              target="_blank"
              rel="noopener"
              :href="previewUrl"
              class="button button--flat"
              v-if="!fileStore.req?.isDir && fileStore.req?.type !== 'image'"
            >
              <div>
                <i class="material-icons">open_in_new</i
                >{{ $t("buttons.openFile") }}
              </div>
            </a>
          </div>
        </div>
      </div>
    </template>

    <button
      @click="prev"
      @mouseover="hoverNav = true"
      @mouseleave="hoverNav = false"
      :class="{ hidden: !hasPrevious || !showNav }"
      :aria-label="$t('buttons.previous')"
      :title="$t('buttons.previous')"
    >
      <i class="material-icons">chevron_left</i>
    </button>
    <button
      @click="next"
      @mouseover="hoverNav = true"
      @mouseleave="hoverNav = false"
      :class="{ hidden: !hasNext || !showNav }"
      :aria-label="$t('buttons.next')"
      :title="$t('buttons.next')"
    >
      <i class="material-icons">chevron_right</i>
    </button>
    <link v-if="previousRaw" rel="prefetch" :href="previousRaw" />
    <link v-if="nextRaw" rel="prefetch" :href="nextRaw" />
  </div>
</template>

<script setup lang="ts">
import { useAuthStore } from "@/stores/auth";
import { useFileStore } from "@/stores/file";
import { useLayoutStore } from "@/stores/layout";

import { files as api } from "@/api";
import { createURL } from "@/api/utils";
import { resizePreview } from "@/utils/constants";
import url from "@/utils/url";
import { throttle } from "lodash-es";
import HeaderBar from "@/components/header/HeaderBar.vue";
import Action from "@/components/header/Action.vue";
import {
  documentFormat,
  exceedsPreviewLimit,
  imageLimitBytes,
  imageLimitMB,
} from "@/utils/preview";
import { epubLimitMB } from "@/utils/previewBuffer";
import {
  type AsyncComponentLoader,
  type Component,
  computed,
  defineAsyncComponent,
  h,
  inject,
  onBeforeUnmount,
  onMounted,
  ref,
  shallowRef,
  watch,
} from "vue";
import { useRoute, useRouter } from "vue-router";
import { useI18n } from "vue-i18n";

const { t } = useI18n();

function lazyViewer<T extends Component>(loader: AsyncComponentLoader<T>) {
  return defineAsyncComponent({
    loader,
    loadingComponent: () =>
      h(
        "div",
        { class: "spinner", role: "status", "aria-label": t("files.loading") },
        ["bounce1", "bounce2", "bounce3"].map((name) =>
          h("div", { class: name })
        )
      ),
    errorComponent: () =>
      h("div", { class: "info", role: "alert" }, t("files.previewFailed")),
  });
}

const ExtendedImage = lazyViewer(
  () => import("@/components/files/ExtendedImage.vue")
);
const VideoPlayer = lazyViewer(
  () => import("@/components/files/VideoPlayer.vue")
);
const CsvViewer = lazyViewer(() => import("@/components/files/CsvViewer.vue"));
const EpubViewer = lazyViewer(
  () => import("@/components/files/EpubViewer.vue")
);
const PresentationViewer = lazyViewer(
  () => import("@/components/files/PresentationViewer.vue")
);
const WordViewer = lazyViewer(
  () => import("@/components/files/WordViewer.vue")
);
const SpreadsheetViewer = lazyViewer(
  () => import("@/components/files/SpreadsheetViewer.vue")
);
const ArchiveViewer = lazyViewer(
  () => import("@/components/files/ArchiveViewer.vue")
);
const MarkdownViewer = lazyViewer(
  () => import("@/components/files/MarkdownViewer.vue")
);

const mediaTypes: ResourceType[] = ["image", "video", "audio", "blob"];

const previousItem = shallowRef<ResourceItem>();
const nextItem = shallowRef<ResourceItem>();
const listing = shallowRef<ResourceItem[] | null>(null);
let listingController: AbortController | undefined;
let listingPath = "";
const name = ref<string>("");
const fullSize = ref<boolean>(false);
const showNav = ref<boolean>(true);
const navTimeout = ref<null | number>(null);
const hoverNav = ref<boolean>(false);
const autoPlay = ref<boolean>(false);
const previousRaw = computed(() => prefetchUrl(previousItem.value));
const nextRaw = computed(() => prefetchUrl(nextItem.value));
const csvContent = computed(
  () => fileStore.req?.rawContent ?? fileStore.req?.content ?? ""
);

const player = ref<HTMLVideoElement | HTMLAudioElement | null>(null);

const $showError = inject<IToastError>("$showError")!;

const authStore = useAuthStore();
const fileStore = useFileStore();
const layoutStore = useLayoutStore();
const route = useRoute();
const router = useRouter();
const hasPrevious = computed(() => !!previousItem.value);
const hasNext = computed(() => !!nextItem.value);

const downloadUrl = computed(() =>
  fileStore.req ? api.getDownloadURL(fileStore.req, false) : ""
);

const directUrl = computed(() =>
  fileStore.req ? api.getDownloadURL(fileStore.req, true) : ""
);

const previewUrl = computed(() => {
  if (!fileStore.req) {
    return "";
  }

  if (fileStore.req.type === "image" && !fullSize.value) {
    return api.getPreviewURL(fileStore.req, "big");
  }

  if (isEpub.value) {
    return createURL("api/raw" + fileStore.req.path, {});
  }

  return api.getDownloadURL(fileStore.req, true);
});

const format = computed(() => documentFormat(fileStore.req?.extension));
const unavailable = computed(() => {
  const file = fileStore.req;
  if (!authStore.user?.perm.download) return t("errors.forbidden");
  if (file?.type === "image" && file.size > imageLimitBytes)
    return t("files.previewTooLarge", { limit: imageLimitMB });
  if (file && isEpub.value && file.size > epubLimitMB * 1024 * 1024)
    return t("files.previewTooLarge", { limit: epubLimitMB });
  if (file && exceedsPreviewLimit(file.extension, file.size)) {
    return t("files.previewTooLarge", { limit: format.value?.limitMB });
  }
  if (
    !format.value &&
    !isEpub.value &&
    !isPdf.value &&
    !["audio", "video", "image"].includes(file?.type ?? "")
  )
    return t("files.noPreview");
  return "";
});
const isPdf = computed(
  () =>
    fileStore.req?.type === "pdf" ||
    fileStore.req?.extension.toLowerCase() === ".pdf"
);
const isEpub = computed(
  () => fileStore.req?.extension.toLowerCase() === ".epub"
);
const isCsv = computed(() => format.value?.kind === "csv");
const isMarkdown = computed(() => format.value?.kind === "markdown");
const showHeader = computed(
  () =>
    showNav.value ||
    isPdf.value ||
    isEpub.value ||
    !!format.value ||
    !!unavailable.value
);
const isInteractiveViewer = computed(
  () => !!format.value && !isCsv.value && !isMarkdown.value
);

const isResizeEnabled = computed(() => resizePreview);

const subtitles = computed(() => {
  if (fileStore.req?.subtitles) {
    return api.getSubtitlesURL(fileStore.req);
  }
  return [];
});

const videoOptions = computed(() => {
  return { autoplay: autoPlay.value };
});

watch(
  () => route.path,
  () => {
    if (route.name !== "Files" || route.path.endsWith("/")) {
      listingController?.abort();
      return;
    }
    updatePreview();
    toggleNavigation();
  }
);

onMounted(() => {
  window.addEventListener("keydown", key);
  const previous = fileStore.oldReq;
  if (previous?.isDir) {
    listingPath = previous.url.replace(/\/$/, "");
    listing.value = previous.items;
  }
  updatePreview();
  if (format.value || isEpub.value || isPdf.value) toggleNavigation();
});

onBeforeUnmount(() => {
  window.removeEventListener("keydown", key);
  listingController?.abort();
  toggleNavigation.cancel();
  if (navTimeout.value) clearTimeout(navTimeout.value);
});

const deleteFile = () => {
  layoutStore.showHover({
    prompt: "delete",
    confirm: () => {
      if (listing.value === null) {
        return;
      }

      const index = listing.value.findIndex((item) => item.name == name.value);
      if (index >= 0) listing.value.splice(index, 1);

      if (hasNext.value) {
        next();
      } else if (!hasPrevious.value && !hasNext.value) {
        const nearbyItem = listing.value[Math.max(0, index - 1)];
        fileStore.preselect = nearbyItem?.path;

        close();
      } else {
        prev();
      }
    },
  });
};

const prev = () => {
  hoverNav.value = false;
  if (previousItem.value) router.replace({ path: previousItem.value.url });
};

const next = () => {
  hoverNav.value = false;
  if (nextItem.value) router.replace({ path: nextItem.value.url });
};

const key = (event: KeyboardEvent) => {
  if (event.defaultPrevented || layoutStore.currentPrompt !== null) {
    return;
  }
  if (
    event.key !== "Escape" &&
    event.target instanceof Element &&
    event.target.closest(
      "input, textarea, select, button, a, audio, [contenteditable=true]"
    )
  )
    return;
  // 当查看器自身需要消费键盘事件（视频进度、PPT/Word/Excel/压缩包翻页）
  // 时，不要把方向键和 Enter 占用来切换文件。
  const isVideo = fileStore.req?.type === "video";
  const captureNavigation =
    !isVideo && !isInteractiveViewer.value && !isEpub.value;
  if (event.which === 13) {
    // enter — 播放器本身不消费 Enter，保留上游“切换到下一个文件”的行为。
    if ((captureNavigation || isVideo) && hasNext.value) next();
  } else if (event.which === 39) {
    // right arrow
    if (captureNavigation && hasNext.value) next();
  } else if (event.which === 37) {
    // left arrow
    if (captureNavigation && hasPrevious.value) prev();
  } else if (event.which === 27) {
    // esc
    close();
  }
};
const updatePreview = async () => {
  if (player.value && player.value.paused && !player.value.ended) {
    autoPlay.value = false;
  }

  const parent = url.removeLastDir(route.path);
  name.value = decodeURIComponent(route.path.split("/").pop() || "");
  previousItem.value = nextItem.value = undefined;
  if (parent !== listingPath || !listing.value) {
    listing.value = null;
    listingPath = parent;
    listingController?.abort();
    listingController = new AbortController();
    const { signal } = listingController;
    try {
      const res = await api.fetch(parent, signal);
      if (signal.aborted) return;
      listing.value = res.items;
    } catch (error) {
      if (!signal.aborted && error instanceof Error) $showError(error);
      return;
    }
  }
  const items = listing.value;
  const index = items.findIndex((item) => item.name === name.value);
  if (index < 0) return;
  for (let i = index - 1; i >= 0; i--) {
    if (mediaTypes.includes(items[i].type)) {
      previousItem.value = items[i];
      break;
    }
  }
  for (let i = index + 1; i < items.length; i++) {
    if (mediaTypes.includes(items[i].type)) {
      nextItem.value = items[i];
      break;
    }
  }
};

const prefetchUrl = (item?: ResourceItem) => {
  if (
    layoutStore.loading ||
    fileStore.req?.type !== "image" ||
    unavailable.value ||
    item?.type !== "image" ||
    item.size > imageLimitBytes ||
    fullSize.value ||
    !resizePreview
  )
    return "";
  return api.getPreviewURL(item, "big");
};

const toggleSize = () => (fullSize.value = !fullSize.value);

const toggleNavigation = throttle(function () {
  showNav.value = true;

  if (navTimeout.value) {
    clearTimeout(navTimeout.value);
  }

  navTimeout.value = window.setTimeout(() => {
    showNav.value = hoverNav.value;
    navTimeout.value = null;
  }, 1500);
}, 500);

const close = () => {
  const uri = url.removeLastDir(route.path) + "/";
  router.push({ path: uri });
};

const onScroll = (event: WheelEvent | TouchEvent) => {
  if (format.value || isEpub.value || isPdf.value) return;
  event.preventDefault();
  event.stopPropagation();
};

const download = () => window.open(downloadUrl.value);
const openDirect = () => window.open(directUrl.value);

const editAsText = () => {
  router.push({ path: route.path, query: { edit: "true" } });
};
</script>
