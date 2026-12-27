import { parseCsvPreview, type CsvInput } from "./csv";

self.onmessage = (event: MessageEvent<CsvInput>) => {
  self.postMessage(parseCsvPreview(event.data));
};
