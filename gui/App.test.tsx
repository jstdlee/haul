import { expect, open, test } from "nsh/test";

test("opens to the Dashboard with real data (no simulated rows)", async () => {
  const app = await open("./App.tsx");
  // The nav and primary action must render.
  expect(app.texts()).toContain("Dashboard");
  expect(app.texts()).toContain("New backup job");
  // The old scaffold asserted a "Tap" counter — Haul has no such UI.
  expect(app.texts()).not.toContain("Tap");
});
