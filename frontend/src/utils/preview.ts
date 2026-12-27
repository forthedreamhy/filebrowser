// Match the server-side limits in img/service.go.
export const imageLimitMB = 50;
export const imageLimitBytes = imageLimitMB * 1024 * 1024;

// Keep routing, the preview UI and the raw response size check in sync.
const formats = [
  { kind: "csv", limitMB: 5, extensions: [".csv"] },
  { kind: "markdown", limitMB: 5, extensions: [".md", ".markdown"] },
  {
    kind: "word",
    limitMB: 50,
    extensions: [".doc", ".dot", ".docx", ".docm", ".dotx", ".dotm"],
  },
  {
    kind: "presentation",
    limitMB: 50,
    extensions: [
      ".ppt",
      ".pot",
      ".pptx",
      ".ppsx",
      ".potx",
      ".pptm",
      ".ppsm",
      ".potm",
    ],
  },
  {
    kind: "spreadsheet",
    limitMB: 100,
    extensions: [".xlsx", ".xls", ".xlsm", ".xlsb", ".ods"],
  },
  {
    kind: "archive",
    limitMB: 50,
    extensions: [".zip", ".rar", ".7z", ".tar", ".gz", ".tgz"],
  },
] as const;

export function documentFormat(extension?: string) {
  const ext = extension?.toLowerCase();
  return formats.find(({ extensions }) => extensions.some((v) => v === ext));
}

export function exceedsPreviewLimit(extension: string, bytes: number) {
  const format = documentFormat(extension);
  return !!format && bytes > format.limitMB * 1024 * 1024;
}
