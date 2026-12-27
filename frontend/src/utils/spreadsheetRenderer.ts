import plugin from "@file-viewer/renderer-spreadsheet";
import { spreadsheetPreview } from "./archiveLimits";

// Use the same parser input for standalone and nested workbooks. The viewer
// keeps its original file and download actions outside this render handler.
const spreadsheetRenderer: typeof plugin = {
  ...plugin,
  handlers: plugin.handlers?.map((registration) => ({
    ...registration,
    handler: (buffer, ...args) =>
      registration.handler(spreadsheetPreview(buffer), ...args),
  })),
};

export default spreadsheetRenderer;
