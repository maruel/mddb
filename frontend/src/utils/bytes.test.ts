// Tests binary byte formatting in each language.

import { describe, it } from "node:test";
import * as i18n from "@solid-primitives/i18n";
import { expect } from "@tests/expect";
import { dict as de } from "../i18n/dictionaries/de";
import { dict as en } from "../i18n/dictionaries/en";
import { dict as fr } from "../i18n/dictionaries/fr";
import type { Dictionary } from "../i18n/types";
import { formatBytes } from "./bytes";

// Returns a translator over one dictionary, as I18nProvider builds it.
function translator(dict: Dictionary) {
  const flat: Record<string, unknown> = i18n.flatten({ ...dict });
  return (key: string, args?: Record<string, string | number>) => i18n.resolveTemplate(String(flat[key]), args ?? {});
}

describe("formatBytes", () => {
  it("picks the largest binary unit", () => {
    const t = translator(en);
    expect(formatBytes(0, "en", t)).toBe("0 B");
    expect(formatBytes(1, "en", t)).toBe("1 B");
    expect(formatBytes(1023, "en", t)).toBe("1,023 B");
    expect(formatBytes(1536 * 1024, "en", t)).toBe("1.5 MB");
    expect(formatBytes(1024 ** 3, "en", t)).toBe("1.0 GB");
    expect(formatBytes(1024 ** 5, "en", t)).toBe("1,024.0 TB");
  });

  it("formats the number and the unit for the locale", () => {
    expect(formatBytes(1536 * 1024, "fr", translator(fr))).toBe("1,5 Mo");
    expect(formatBytes(512, "fr", translator(fr))).toBe("512 o");
    expect(formatBytes(1536 * 1024, "de", translator(de))).toBe("1,5 MB");
  });
});
