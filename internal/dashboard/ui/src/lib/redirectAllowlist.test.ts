import { describe, expect, it } from "vitest";
import { parseRedirectAllowlist, redirectAllowlistToText } from "./redirectAllowlist";

describe("redirectAllowlistToText", () => {
  it("joins a stored list one URL per line", () => {
    expect(redirectAllowlistToText(["https://a.example/x", "http://127.0.0.1:*/cb/*"])).toBe(
      "https://a.example/x\nhttp://127.0.0.1:*/cb/*",
    );
  });

  it("shows an empty field for a missing or empty value", () => {
    expect(redirectAllowlistToText(undefined)).toBe("");
    expect(redirectAllowlistToText(null)).toBe("");
    expect(redirectAllowlistToText([])).toBe("");
  });

  it("does not throw when the stored value is not an array (older versions never validated it)", () => {
    expect(redirectAllowlistToText("https://a.example/x")).toBe("");
    expect(redirectAllowlistToText({ 0: "https://a.example/x" })).toBe("");
    expect(redirectAllowlistToText(42)).toBe("");
  });

  it("drops non-string items instead of printing them", () => {
    expect(redirectAllowlistToText(["https://a.example/x", 7, null, { a: 1 }])).toBe("https://a.example/x");
  });
});

describe("parseRedirectAllowlist", () => {
  it("splits lines, trims and drops blanks", () => {
    expect(parseRedirectAllowlist("  https://a.example/x \n\n http://127.0.0.1:*/cb/*\n")).toEqual([
      "https://a.example/x",
      "http://127.0.0.1:*/cb/*",
    ]);
  });

  it("returns an empty list for blank input so the key is still sent to clear the stored list", () => {
    expect(parseRedirectAllowlist("")).toEqual([]);
    expect(parseRedirectAllowlist(" \n  ")).toEqual([]);
  });
});
