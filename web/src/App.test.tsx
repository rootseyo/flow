import { afterEach, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { App } from "./App";
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});
test("first run shows the administrator step and supports Korean", async () => {
  vi.stubGlobal(
    "fetch",
    vi
      .fn()
      .mockResolvedValue(new Response(JSON.stringify({ configured: false }))),
  );
  render(<App />);
  await screen.findByRole("heading", {
    name: "Create your administrator account",
  });
  fireEvent.change(screen.getByLabelText("Language"), {
    target: { value: "ko" },
  });
  await screen.findByRole("heading", { name: "관리자 계정 만들기" });
});
test("failed bootstrap status offers retry", async () => {
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new Error("offline")));
  render(<App />);
  await screen.findByRole("button", { name: /Try again|다시 시도/ });
});
