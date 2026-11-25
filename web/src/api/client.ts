import type { operations } from "./schema";
export type Identity =
  operations["currentIdentity"]["responses"][200]["content"]["application/json"];
type SetupState =
  operations["setupStatus"]["responses"][200]["content"]["application/json"];
type SetupForm =
  operations["createAdministrator"]["requestBody"]["content"]["application/json"];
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
export function api(path: "setup"): Promise<SetupState>;
export function api(path: "auth/me"): Promise<Identity>;
export function api(path: "setup", body: SetupForm): Promise<void>;
export function api(path: "auth/login", body: Credentials): Promise<void>;
export function api(
  path: "auth/logout",
  body: Record<string, never>,
): Promise<void>;
export async function api(path: string, body?: unknown) {
  return request(path, body === undefined ? "GET" : "POST", body);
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
    throw new ApiError(problem.error || "failed", problem.detail || "");
  }
  return response.status === 204 || (path === "setup" && method === "POST")
    ? (undefined as T)
    : response.json();
}
