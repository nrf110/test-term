import { describe, test, expect } from "bun:test";

describe("arithmetic", () => {
  test("adds", () => expect(1 + 1).toBe(2));
  test("fails intentionally", () => expect(1 + 1).toBe(3));
  test.skip("skipped", () => {});
  test.todo("future");
  describe("nested", () => {
    test("still adds", () => expect(2 + 2).toBe(4));
  });
  test.each([1, 2])("same label", (value) => expect(value).toBe(1));
});
