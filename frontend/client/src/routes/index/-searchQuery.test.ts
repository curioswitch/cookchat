import { searchQuery } from "./-searchQuery";
import { describe, expect, test } from "bun:test";

describe("searchQuery", () => {
  test("uses the typed text when no appliance is chosen", () => {
    expect(searchQuery("  カレー ", null)).toBe("カレー");
    expect(searchQuery("", null)).toBe("");
  });

  test("searches for the appliance alone when nothing is typed", () => {
    expect(searchQuery("", "hotcook")).toBe("ホットクック");
    expect(searchQuery("  ", "recolte")).toBe("レコルト");
  });

  test("adds the appliance to the typed text", () => {
    expect(searchQuery("カレー", "hotcook")).toBe("ホットクック カレー");
    expect(searchQuery("ポタージュ", "recolte")).toBe("レコルト ポタージュ");
  });

  test("does not repeat an appliance the user already typed", () => {
    expect(searchQuery("ホットクック カレー", "hotcook")).toBe(
      "ホットクック カレー",
    );
  });
});
