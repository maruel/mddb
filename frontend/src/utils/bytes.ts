// Formats byte counts with binary multiples, as the server reports sizes and limits.

type Translate = (key: string, args?: Record<string, string | number>) => string;

const UNITS = ["bytes", "kilobytes", "megabytes", "gigabytes", "terabytes"] as const;

/**
 * Formats bytes as a size such as "512 B" or "1.5 MB" in English, dividing by
 * 1024 per unit. The number follows locale and the unit symbol comes from the
 * `units` translations.
 */
export function formatBytes(bytes: number, locale: string, t: Translate): string {
  const i = bytes > 0 ? Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), UNITS.length - 1) : 0;
  const digits = i > 0 ? 1 : 0;
  const value = new Intl.NumberFormat(locale, { minimumFractionDigits: digits, maximumFractionDigits: digits }).format(
    bytes / Math.pow(1024, i),
  );
  return t(`units.${UNITS[i]}`, { value });
}
