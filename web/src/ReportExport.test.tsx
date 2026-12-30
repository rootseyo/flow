import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { ReportExport } from "./ReportExport";

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

test("the chosen period is downloaded with its byte order mark", async () => {
  const created: Blob[] = [];
  vi.spyOn(URL, "createObjectURL").mockImplementation((blob) => {
    created.push(blob as Blob);
    return "blob:report";
  });
  vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => undefined);
  const names: string[] = [];
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
    names.push(this.download);
  });
  const csv = new Blob(["\ufeffa,b"]);
  const mock = vi.fn<(url: string) => Promise<unknown>>(async () => ({ ok: true, blob: async () => csv }));
  vi.stubGlobal("fetch", mock);
  render(<ReportExport lang="ko" />);
  fireEvent.change(screen.getByLabelText("시작일"), { target: { value: "2026-11-01" } });
  fireEvent.change(screen.getByLabelText("종료일"), { target: { value: "2026-11-30" } });
  fireEvent.click(screen.getByRole("button", { name: "CSV 내려받기" }));
  await vi.waitFor(() => expect(names).toEqual(["brightflow-report-2026-11-01-2026-11-30.csv"]));
  expect(mock.mock.calls[0][0]).toBe("/api/v1/reports/approvals?from=2026-11-01&to=2026-11-30&lang=ko");
  expect(created[0].size).toBe(6);
});

test("a refused period is explained", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ error: "invalid_report_period" }, { status: 422 })));
  render(<ReportExport lang="en" />);
  fireEvent.click(screen.getByRole("button", { name: "Download CSV" }));
  expect((await screen.findByRole("alert")).textContent).toContain("366 days");
});

test.each([
  ["Asia/Seoul", "2027-01-01", "2027-01-01"],
  ["UTC", "2026-12-01", "2026-12-31"],
])("the period starts as this month in the workspace time zone %s", (timezone, from, to) => {
  vi.useFakeTimers({ now: new Date("2026-12-31T16:04:00Z") });
  render(<ReportExport lang="en" timezone={timezone} />);
  expect((screen.getByLabelText("From") as HTMLInputElement).value).toBe(from);
  expect((screen.getByLabelText("To") as HTMLInputElement).value).toBe(to);
});
