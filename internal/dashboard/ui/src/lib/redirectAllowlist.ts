// The stored value comes straight from the config API, which older versions never validated:
// anything that is not an array of strings (a string, an object) shows as an empty field instead
// of crashing the whole tab, so the admin can still fix it by saving a valid list.
export function redirectAllowlistToText(value: unknown): string {
  return Array.isArray(value) ? value.filter((v): v is string => typeof v === "string").join("\n") : "";
}

// One URL per line; blank lines and surrounding spaces are dropped. The server validates and
// normalizes each entry (scheme/host lowercased, duplicates removed).
export function parseRedirectAllowlist(value: string): string[] {
  return value.split("\n").map((line) => line.trim()).filter(Boolean);
}
