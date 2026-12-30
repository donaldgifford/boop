// The DOM must exist before the overlays and user-event load: keep this first.
import { withDOM } from "../../testing/dom";

import { describe, expect, test } from "bun:test";
import { TimeZoneProvider } from "@donaldgifford/design-system/blocks/time";
import { cleanup, render } from "@testing-library/react";

import { event } from "../../testing/data";
import { EventTimeline } from "./events";

withDOM(cleanup);

const at = "2026-11-24T10:41:02Z";

function timeline(zone: "local" | "utc") {
  const { container } = render(
    <TimeZoneProvider initial={zone}>
      <EventTimeline events={[{ ...event, occurred_at: at, summary: "next run 2026-11-25T10:39:55Z" }]} />
    </TimeZoneProvider>,
  );
  const time = container.querySelector("time");
  return { time, row: time?.closest("li")?.textContent ?? "" };
}

describe("EventTimeline", () => {
  test("a row's time is a <time>; UTC is labelled, there and in the summary", () => {
    const { time, row } = timeline("utc");
    expect(time?.getAttribute("datetime")).toBe(at);
    expect(row).toContain("2026-11-24 10:41 UTC");
    expect(row).toContain("next run 2026-11-25 10:39 UTC");
  });

  test("local time is unlabelled", () => {
    const { time, row } = timeline("local");
    expect(time?.textContent).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/);
    expect(row).not.toContain("UTC");
  });
});
