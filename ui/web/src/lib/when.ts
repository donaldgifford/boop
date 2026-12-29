import { formatTime, type Zone } from "@donaldgifford/design-system/lib/time";

// rfc3339 matches the UTC times the worker writes into summaries
// ("next run 2026-11-25T10:39:55Z").
const rfc3339 = /\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z/g;

// localizeTimes formats every UTC time in text in the chosen zone. UTC
// is labelled, so a shared screenshot is unambiguous.
export function localizeTimes(text: string, zone: Zone): string {
  return text.replace(rfc3339, (iso) => {
    const time = formatTime(iso, { zone });
    return zone === "utc" ? `${time} UTC` : time;
  });
}
