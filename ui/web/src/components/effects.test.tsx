// The DOM must exist before the overlays and user-event load: keep this first.
import { withDOM } from "../../testing/dom";

import { describe, expect, test } from "bun:test";
import { cleanup, render } from "@testing-library/react";

import { EffectCounts } from "./effects";

withDOM(cleanup);

describe("EffectCounts", () => {
  test("an image mark and a remains figure, heard as one phrase", () => {
    const { container, getByText } = render(<EffectCounts counts={{ high: 3 }} image remains={{ medium: 2 }} />);
    expect(container.querySelector("[data-slot=effect-counts-image]")).toBeTruthy();
    expect(getByText("image: 3 high; remains 2 medium").closest("[aria-hidden]")).toBeNull();
    expect(getByText("3 high").closest("[aria-hidden]")).toBeTruthy();
    expect(getByText("2 medium").closest("[aria-hidden]")).toBeTruthy();
  });

  test("what remains is shown when nothing is fixed, not the empty text", () => {
    const { getByText, queryByText } = render(<EffectCounts counts={{}} image remains={{ medium: 2 }} empty="nothing known" />);
    expect(getByText("image: none; remains 2 medium")).toBeTruthy();
    expect(queryByText("nothing known")).toBeNull();
  });

  test("nothing at all is the empty text, with no image mark", () => {
    const { container } = render(<EffectCounts counts={{}} image remains={{}} empty="nothing known" />);
    expect(container.textContent).toBe("nothing known");
    expect(container.querySelector("[data-slot=effect-counts-image]")).toBeNull();
  });

  test("with neither extra it is the plain counts", () => {
    const { container } = render(<EffectCounts counts={{ high: 3 }} />);
    expect(container.querySelector("[data-slot=effect-counts]")).toBeNull();
    expect(container.querySelector("[data-slot=severity-counts]")).toBeTruthy();
  });
});
