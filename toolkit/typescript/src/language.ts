import { posix } from "node:path";
import catalog from "./languages.json" with { type: "json" };

/** The generated catalog follows the pinned CodeGraph frontends. */
export function language(path: string): string {
  const base = posix.basename(path);
  const ext = base.includes(".") ? base.slice(base.lastIndexOf(".")).toLowerCase() : "";
  const languages: Record<string, string> = catalog;
  return languages[ext] ?? "";
}
