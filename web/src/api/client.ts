import type { operations } from "./schema";
export type Identity =
  operations["currentIdentity"]["responses"][200]["content"]["application/json"];
type Credentials =
  operations["login"]["requestBody"]["content"]["application/json"];
export class ApiError extends Error {
  constructor(
    message: string,
    readonly detail = "",
  ) {
    super(message);
  }
}
export function api(path: "auth/me"): Promise<Identity>;
export function api(path: "auth/login", body: Credentials): Promise<void>;
export function api(
  path: "auth/logout",
  body: Record<string, never>,
): Promise<void>;
export async function api(path: string, body?: unknown) {
  return request(path, body === undefined ? "GET" : "POST", body);
}
let onUnauthorized: (() => void) | null = null;
/** Registers a callback invoked when an authenticated API call returns 401. */
export function setUnauthorizedHandler(fn: (() => void) | null): void {
  onUnauthorized = fn;
}

export async function request<T>(
  path: string,
  method = "GET",
  body?: unknown,
): Promise<T> {
  const response = await fetch("/api/v1/" + path, {
    method,
    ...(body === undefined
      ? {}
      : {
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(body),
        }),
  });
  if (!response.ok) {
    const problem = await response.json().catch(() => ({}));
    const code = problem.error || "failed";
    if (
      response.status === 401 &&
      code === "sign_in_required" &&
      !path.startsWith("auth/") &&
      onUnauthorized
    ) {
      onUnauthorized();
    }
    throw new ApiError(code, problem.detail || "");
  }
  // 204 and bodiless 202 responses (sign-up, reset requests) carry no JSON.
  const text = response.status === 204 ? "" : await response.text();
  return (text ? JSON.parse(text) : undefined) as T;
}
