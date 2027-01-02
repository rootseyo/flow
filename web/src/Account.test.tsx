import { afterEach, expect, test, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { Account } from "./Account";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function open(accepted: object) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) =>
      url.endsWith("auth/options")
        ? Response.json({
            signup: true,
            email: true,
            google: false,
            passwordReset: true,
            termsUrl: "https://example.test/terms",
            privacyUrl: "https://example.test/privacy",
            termsVersion: "2026-12",
            privacyVersion: "2026-11",
          })
        : Response.json({
            email: "a@example.test",
            name: "A",
            hasPassword: true,
            google: false,
            createdAt: "2026-11-01T00:00:00Z",
            sharedWorkspaces: 0,
            ...accepted,
          }),
    ),
  );
  render(<Account lang="en" back={() => {}} onDeleted={() => {}} />);
}

test("Account shows the accepted policy versions and links only matching pages", async () => {
  open({
    termsVersion: "2026-10",
    privacyVersion: "2026-11",
    policiesAcceptedAt: "2026-11-05T03:00:00Z",
  });
  const link = await screen.findByRole("link", { name: "Privacy Policy" });
  expect(link.getAttribute("href")).toBe("https://example.test/privacy");
  const panel = screen.getByTestId("accepted-policies");
  expect(panel.textContent).toContain("version 2026-10");
  expect(panel.textContent).toContain("version 2026-11");
  expect(panel.textContent).toContain("Accepted on");
  // The published terms are newer than the accepted ones.
  expect(screen.queryByRole("link", { name: "Terms of Service" })).toBeNull();
});

test("Account leaves the policies out when none were accepted", async () => {
  open({});
  await screen.findByRole("heading", { name: "a@example.test" });
  expect(screen.queryByTestId("accepted-policies")).toBeNull();
});
