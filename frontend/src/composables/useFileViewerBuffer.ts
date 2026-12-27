import { computed, onWatcherCleanup, ref, watch } from "vue";
import { useI18n } from "vue-i18n";

import { fetchURL } from "@/api/utils";
import { documentFormat, exceedsPreviewLimit } from "@/utils/preview";
import { readPreviewBody } from "@/utils/previewBuffer";
import { checkArchiveContents } from "@/utils/archiveLimits";
import { encodePath } from "@/utils/url";
import { useFileStore } from "@/stores/file";

// 为 FileViewer 系列预览组件统一拉取原始文件 Buffer。
// 组件只需要关心渲染器与配置，文件加载、错误处理、文件名同步都在这里完成。
export function useFileViewerBuffer() {
  const fileStore = useFileStore();
  const { t } = useI18n();

  const file = ref<ArrayBuffer | null>(null);
  const loadError = ref("");

  const name = computed(() => fileStore.req?.name ?? "");

  const load = async () => {
    const req = fileStore.req;
    file.value = null;
    loadError.value = "";

    if (!req || req.isDir) {
      return;
    }

    const { path, extension, size } = req;
    const format = documentFormat(extension);
    const checkSize = (bytes: number) => {
      if (format && exceedsPreviewLimit(extension, bytes)) {
        throw new Error(t("files.previewTooLarge", { limit: format.limitMB }));
      }
    };

    // 切换或关闭预览时中止读取。即使再次打开同一路径，也只接受最新请求。
    const controller = new AbortController();
    const { signal } = controller;
    onWatcherCleanup(() => controller.abort());
    const isCurrent = () => !signal.aborted && fileStore.req?.path === path;

    try {
      checkSize(size);
      const res = await fetchURL(`/api/raw${encodePath(path)}`, { signal });
      if (!isCurrent()) return;
      // /api/raw 以 202 表示无权读取，不能将响应当成文件交给解析器。
      if (res.status === 202) throw new Error(t("files.previewFailed"));
      const buffer = await readPreviewBody(res, signal, checkSize);
      if (!isCurrent()) return;
      if (!(await checkArchiveContents(buffer, signal)))
        throw new Error(t("files.previewResourceLimit"));
      if (isCurrent()) file.value = buffer;
    } catch (e: any) {
      if (isCurrent()) {
        controller.abort();
        loadError.value = e?.message || t("files.previewFailed");
      }
    }
  };

  watch(() => fileStore.req?.path, load, { immediate: true });

  return { file, loadError, name };
}
