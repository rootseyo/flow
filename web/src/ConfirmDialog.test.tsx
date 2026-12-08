import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { ConfirmDialog } from "./ConfirmDialog";
import "./locale";

afterEach(() => {
  cleanup();
});

test("ConfirmDialog manages focus, accessible name, and confirm/cancel/escape", () => {
  const onConfirm = vi.fn();
  const onCancel = vi.fn();

  function Harness({ open, destructive = true }: { open: boolean; destructive?: boolean }) {
    return (
      <div>
        <button type="button">Opener</button>
        <ConfirmDialog
          open={open}
          title="Remove member?"
          body="This removes Bob from the workspace."
          confirmLabel="Remove"
          cancelLabel="Cancel"
          destructive={destructive}
          onConfirm={onConfirm}
          onCancel={onCancel}
        />
      </div>
    );
  }

  const { rerender } = render(<Harness open={false} />);
  const opener = screen.getByRole("button", { name: "Opener" });
  opener.focus();
  expect(document.activeElement).toBe(opener);

  rerender(<Harness open={true} destructive={true} />);
  const dialog = screen.getByRole("dialog", { name: "Remove member?" });
  expect(dialog).toBeTruthy();
  expect(document.activeElement).toBe(
    screen.getByRole("button", { name: "Cancel" }),
  );

  fireEvent.keyDown(dialog, { key: "Escape" });
  expect(onCancel).toHaveBeenCalledTimes(1);

  fireEvent.click(screen.getByRole("button", { name: "Remove" }));
  expect(onConfirm).toHaveBeenCalledTimes(1);

  rerender(<Harness open={false} />);
  expect(document.activeElement).toBe(opener);
});
