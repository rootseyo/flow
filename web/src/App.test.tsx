import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { App } from "./App";
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});
test("signed-out visitors see sign-in with sign-up options, in Korean too", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string) =>
      Promise.resolve(
        url.endsWith("auth/me")
          ? new Response(JSON.stringify({ error: "sign_in_required" }), {
              status: 401,
            })
          : new Response(
              JSON.stringify({
                signup: true,
                email: true,
                google: true,
                passwordReset: true,
                termsUrl: "https://example.test/terms",
                privacyUrl: "https://example.test/privacy",
                termsVersion: "1",
                privacyVersion: "1",
              }),
            ),
      ),
    ),
  );
  render(<App />);
  await screen.findByRole("heading", { name: "Sign in to BrightFlow" });
  await screen.findByRole("button", { name: "Continue with Google" });
  fireEvent.click(screen.getByRole("button", { name: "Create an account" }));
  await screen.findByRole("heading", {
    name: "Create your BrightFlow account",
  });
  fireEvent.change(screen.getByLabelText("Language"), {
    target: { value: "ko" },
  });
  await screen.findByRole("heading", { name: "BrightFlow 계정 만들기" });
});
test("without email delivery, sign-up offers only Google after consent", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string) =>
      Promise.resolve(
        url.endsWith("auth/me")
          ? new Response(JSON.stringify({ error: "sign_in_required" }), {
              status: 401,
            })
          : new Response(
              JSON.stringify({
                signup: true,
                email: false,
                google: true,
                passwordReset: false,
                termsUrl: "https://example.test/terms",
                privacyUrl: "https://example.test/privacy",
                termsVersion: "1",
                privacyVersion: "1",
              }),
            ),
      ),
    ),
  );
  render(<App />);
  fireEvent.click(
    await screen.findByRole("button", { name: "Create an account" }),
  );
  await screen.findByRole("heading", {
    name: "Create your BrightFlow account",
  });
  expect(screen.queryByLabelText("Email")).toBeNull();
  const google = screen.getByRole("button", { name: "Continue with Google" });
  expect(google).toHaveProperty("disabled", true);
  fireEvent.click(screen.getByRole("checkbox"));
  expect(google).toHaveProperty("disabled", false);
});
test("an unreachable server offers retry", async () => {
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new Error("offline")));
  render(<App />);
  await screen.findByRole("button", { name: /Try again|다시 시도/ });
});
