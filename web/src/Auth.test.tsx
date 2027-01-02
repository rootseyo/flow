import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { Auth } from "./Auth";

beforeEach(() => localStorage.clear());
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const hosted = { signup: true, email: true, google: true, passwordReset: true };
const show = () =>
  render(<Auth lang="en" onSignedIn={async () => {}} />).container;

test("Sign-in keeps space for its optional controls until they load", async () => {
  let answer: (r: Response) => void = () => {};
  vi.stubGlobal(
    "fetch",
    vi.fn(() => new Promise<Response>((resolve) => (answer = resolve))),
  );
  const container = show();
  // In the layout, but not offered to anyone yet.
  expect(container.querySelector(".authAlt .google")).toBeTruthy();
  expect(container.querySelectorAll(".authLinks button")).toHaveLength(2);
  expect(screen.queryByRole("button", { name: /Google/ })).toBeNull();
  answer(Response.json(hosted));
  await screen.findByRole("button", { name: /Google/ });
  expect(container.querySelectorAll(".authLinks button")).toHaveLength(2);
});

test("Sign-in remembers that a server has no optional controls", async () => {
  const none = { signup: false, email: false, google: false, passwordReset: false };
  vi.stubGlobal("fetch", vi.fn(async () => Response.json(none)));
  const first = show();
  await vi.waitFor(() =>
    expect(first.querySelector(".authAlt")).toBeNull(),
  );
  cleanup();
  vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>(() => {})));
  const second = show();
  expect(second.querySelector(".authAlt")).toBeNull();
  expect(second.querySelectorAll(".authLinks button")).toHaveLength(0);
});

test("Sign-in shows retry instead of empty space when the options fail", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => Response.json({ error: "failed" }, { status: 500 })),
  );
  const container = show();
  await screen.findByRole("button", { name: "Try again" });
  expect(container.querySelector(".authAlt")).toBeNull();
});
