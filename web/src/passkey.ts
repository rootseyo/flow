/**
 * Passkeys administrators sign remote commands with. Agents pin the public
 * keys at installation and run a command only with a valid signature, so a
 * compromised server cannot run commands of its own.
 */
export type Approval = {
  payload: string;
  credentialId: string;
  authenticatorData: string;
  clientDataJSON: string;
  signature: string;
};

export type ApprovalStep = { agent?: string; label?: string; command: string };

const base64url = (data: ArrayBuffer | Uint8Array) => {
  const bytes = data instanceof Uint8Array ? data : new Uint8Array(data);
  let text = "";
  for (const byte of bytes) text += String.fromCharCode(byte);
  return btoa(text).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
};
const base64 = (data: ArrayBuffer) => {
  let text = "";
  for (const byte of new Uint8Array(data)) text += String.fromCharCode(byte);
  return btoa(text);
};
const fromBase64url = (value: string) => {
  const text = atob(value.replace(/-/g, "+").replace(/_/g, "/"));
  return Uint8Array.from(text, (c) => c.charCodeAt(0));
};

export const passkeysSupported = () =>
  typeof window !== "undefined" && "PublicKeyCredential" in window && !!navigator.credentials;

/** Creates a passkey on this device and returns what the server stores. */
export async function createPasskey(user: { id: string; email: string }) {
  const credential = (await navigator.credentials.create({
    publicKey: {
      challenge: crypto.getRandomValues(new Uint8Array(32)),
      rp: { name: "BrightFlow", id: window.location.hostname },
      user: { id: new TextEncoder().encode(user.id || user.email), name: user.email, displayName: user.email },
      // Ed25519, P-256 and RSA, which Windows Hello may use.
      pubKeyCredParams: [-8, -7, -257].map((alg) => ({ type: "public-key" as const, alg })),
      authenticatorSelection: { userVerification: "required", residentKey: "preferred" },
      attestation: "none",
      timeout: 120000,
    },
  })) as PublicKeyCredential | null;
  const response = credential?.response as AuthenticatorAttestationResponse | undefined;
  const publicKey = response?.getPublicKey?.();
  if (!credential || !publicKey) throw new Error("agent_passkey_unsupported");
  return { credentialId: base64url(credential.rawId), publicKey: base64(publicKey) };
}

/** Signs a payload with one of the given passkeys, asking for Touch ID, a PIN or similar. */
export async function approve(payload: object, credentialIds: string[]): Promise<Approval> {
  const text = JSON.stringify(payload);
  const challenge = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text));
  const credential = (await navigator.credentials.get({
    publicKey: {
      challenge,
      rpId: window.location.hostname,
      allowCredentials: credentialIds.map((id) => ({ type: "public-key" as const, id: fromBase64url(id) })),
      userVerification: "required",
      timeout: 120000,
    },
  })) as PublicKeyCredential | null;
  const response = credential?.response as AuthenticatorAssertionResponse | undefined;
  if (!credential || !response) throw new Error("agent_approval_cancelled");
  return {
    payload: text,
    credentialId: base64url(credential.rawId),
    authenticatorData: base64url(response.authenticatorData),
    clientDataJSON: base64url(response.clientDataJSON),
    signature: base64url(response.signature),
  };
}

/** Approval of one console run, valid for ten minutes. */
export function runPayload(agent: string, command: string) {
  return {
    v: 1,
    type: "run",
    id: crypto.randomUUID(),
    expires: new Date(Date.now() + 10 * 60 * 1000).toISOString(),
    steps: [{ agent, command }],
  };
}

/** Approval of a workflow's fixed commands. */
export function workflowPayload(steps: ApprovalStep[]) {
  return { v: 1, type: "workflow", steps };
}
