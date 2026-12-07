// The DOM must exist before the overlays and user-event load: keep this first.
import { withDOM } from "../../testing/dom";

import { describe, expect, test } from "bun:test";
import { cleanup, render } from "@testing-library/react";

import { hostile } from "../../testing/data";
import { clip, ExternalLink, ExternalLinks, httpsURL, UntrustedText, URLS_SHOWN } from "./untrusted";

withDOM(cleanup);

// DESIGN-0013 § Text that boopd did not write.
describe("untrusted text", () => {
  test("only an https URL with a host is a URL", () => {
    expect(httpsURL("https://nvd.nist.gov/x")?.host).toBe("nvd.nist.gov");
    for (const bad of ["javascript:alert(1)", "JAVASCRIPT:alert(1)", "http://example.com", "data:text/html,<b>x</b>", "/relative", "//evil.example/x", "https:", "not a url", `https://a.example/${"x".repeat(3000)}`]) {
      expect(httpsURL(bad)).toBeUndefined();
    }
  });

  test("a link opens a new tab without opener or referrer, its host as the text", () => {
    const { getByRole } = render(<ExternalLink href="https://github.com/advisories/GHSA-abcd-efgh-ijkl" />);
    const a = getByRole("link");
    expect(a.getAttribute("href")).toBe("https://github.com/advisories/GHSA-abcd-efgh-ijkl");
    expect(a.getAttribute("target")).toBe("_blank");
    expect(a.getAttribute("rel")).toBe("noopener noreferrer");
    expect(a.textContent).toBe("github.com (opens in a new tab)");
  });

  test("anything but https renders no link at all", () => {
    const { container } = render(
      <>
        <ExternalLink href="javascript:alert(1)" />
        <ExternalLinks urls={["javascript:alert(1)", "http://example.com"]} />
      </>,
    );
    expect(container.querySelector("a")).toBeNull();
    expect(container.textContent).toBe("—");
  });

  test("links are deduplicated and capped", () => {
    const urls = Array.from({ length: URLS_SHOWN + 5 }, (_, i) => `https://h${i}.example/`);
    const { container } = render(<ExternalLinks urls={[urls[0] ?? "", ...urls]} />);
    expect(container.querySelectorAll("a")).toHaveLength(URLS_SHOWN);
  });

  test("text stays text, cut at the cap", () => {
    const { container } = render(<UntrustedText text={hostile} />);
    expect(container.querySelector("img, script, a, b")).toBeNull();
    expect(container.textContent).toBe(hostile);
    cleanup();
    expect(render(<UntrustedText text={"y".repeat(20)} max={5} />).container.textContent).toBe("yyyy…");
    expect(clip("short", 10)).toBe("short");
  });
});
