import { test, expect } from "bun:test";
import { existsSync } from "node:fs";

test("waits for release", async () => {
  const gate = process.env.TT_BUN_GATE;
  // Real subprocess integration: the Go test/TUI releases this external gate;
  // fake timers cannot observe a file created by a different process.
  while (gate && !existsSync(gate)) await Bun.sleep(10);
  expect(true).toBe(true);
}, 30000);
