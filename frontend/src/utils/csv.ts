import { CsvError, parse } from "csv-parse/browser/esm/sync";
import { decode } from "@/utils/encodings";

export interface CsvInput {
  content: ArrayBuffer | string;
  delimiter: string[];
  encoding: string;
}

const maxColumns = 256;
const maxRows = 200_000;
const maxCells = 1_000_000;

class CsvPreviewLimit extends Error {}

export function parseCsv({ content, delimiter, encoding }: CsvInput): CsvData {
  const text =
    typeof content === "string" ? content : decode(content, encoding);
  let cells = 0;
  const records: string[][] = parse(text, {
    delimiter,
    bom: true,
    skip_empty_lines: true,
    relax_column_count: true,
    max_record_size: 256 * 1024,
    // Check each field before csv-parse adds it to the current row. A short
    // line of delimiters alone can create thousands of empty cells.
    cast(value, { index, records }) {
      // records is zero while reading the header.
      if (records > 0) cells++;
      if (index >= maxColumns || records > maxRows || cells > maxCells) {
        throw new CsvPreviewLimit("CSV preview limit");
      }
      return value;
    },
  });
  return { headers: records[0] ?? [], rows: records.slice(1) };
}

export function parseCsvPreview(input: CsvInput): CsvData | "limit" | null {
  try {
    return parseCsv(input);
  } catch (error) {
    if (
      error instanceof CsvPreviewLimit ||
      (error instanceof CsvError && error.code === "CSV_MAX_RECORD_SIZE")
    )
      return "limit";
    return null;
  }
}

const maxRenderedRows = 100;
const overscan = 6;
export const rowHeight = 44;
// The scrollport must fit inside the rendered range, even on tall displays.
export const maxTableHeight = (maxRenderedRows - 2 * overscan) * rowHeight;

export function rowWindow(count: number, scrollTop: number, height: number) {
  if (count <= maxRenderedRows) return { start: 0, end: count };
  const length = Math.min(
    maxRenderedRows,
    Math.ceil(height / rowHeight) + 2 * overscan
  );
  const start = Math.max(
    0,
    Math.min(Math.floor(scrollTop / rowHeight) - overscan, count - length)
  );
  return { start, end: Math.min(count, start + length) };
}
