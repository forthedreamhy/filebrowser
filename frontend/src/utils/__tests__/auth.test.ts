import { createPinia, setActivePinia } from "pinia";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { useAuthStore } from "@/stores/auth";
import { fetchURL } from "@/api/utils";
import * as users from "@/api/users";
import {
  login,
  logout,
  parseToken,
  renew,
  switchTeam,
  validateLogin,
} from "@/utils/auth";

const config = vi.hoisted(() => ({
  authMethod: "json",
  logoutPage: "/login",
  baseURL: "/test",
  noAuth: false,
}));
const push = vi.hoisted(() => vi.fn());
vi.mock("@/utils/constants", () => config);
vi.mock("@/router", () => ({ default: { push } }));
vi.mock("@/i18n", () => ({ setLocale: vi.fn() }));
vi.mock("jwt-decode", () => ({
  jwtDecode: (value: string) => claims.get(value),
}));

const claims = new Map<
  string,
  { sid: string; exp: number; user: Partial<IUser> }
>();
const request = vi.fn();
const sid = crypto.randomUUID();

function token(session = sid, id = 1) {
  const value = crypto.randomUUID();
  claims.set(value, {
    sid: session,
    exp: Date.now() / 1000 + 60,
    user: { id, locale: "en" },
  });
  return value;
}

beforeEach(() => {
  setActivePinia(createPinia());
  vi.useFakeTimers();
  const location = { protocol: "https:", reload: vi.fn(), replace: vi.fn() };
  vi.stubGlobal("location", location);
  vi.stubGlobal(
    "window",
    Object.assign(new EventTarget(), { location, setTimeout })
  );
  vi.stubGlobal("document", { location });
  vi.stubGlobal("fetch", request.mockReset());
  const storage = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => storage.set(key, value),
  });
  push.mockClear();
  config.authMethod = "json";
  config.logoutPage = "/login";
  config.noAuth = false;
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  claims.clear();
});

it("logs out locally even if the server cannot be reached", () => {
  const jwt = token();
  parseToken(jwt);
  request.mockRejectedValueOnce(new Error("offline"));
  logout();
  expect(request).toHaveBeenCalledWith("/test/api/logout", {
    method: "POST",
    headers: { "X-Auth": jwt },
    keepalive: true,
  });
  expect(useAuthStore().user).toBeNull();
  expect(localStorage.getItem("jwt")).toBeFalsy();
  expect(document.cookie).toContain("Max-Age=0");
  vi.advanceTimersByTime(60000);
  expect(push).toHaveBeenCalledTimes(1);
});

it("switches to the team root and ignores late replies from the old directory", async () => {
  const home = token();
  const team = token();
  claims.get(team)!.user.teamID = 7;
  parseToken(home);
  const pending = Promise.withResolvers<Response>();
  request.mockReturnValueOnce(pending.promise);
  const renewal = renew(home);
  request.mockResolvedValueOnce(new Response(team));
  await switchTeam(7);
  pending.resolve(new Response(token()));
  await renewal;
  expect(request).toHaveBeenLastCalledWith("/test/api/teams/7/switch", {
    method: "POST",
    headers: { "X-Auth": home },
  });
  expect(location.replace).toHaveBeenCalledWith("/test/files/");
  expect(localStorage.getItem("jwt")).toBe(team);
  expect(useAuthStore().jwt).toBe(home);
});

it("reloads another tab at the new root without applying its access to old files", () => {
  const home = token(),
    team = token();
  claims.get(team)!.user.teamID = 8;
  parseToken(home);
  localStorage.setItem("jwt", team);
  window.dispatchEvent(Object.assign(new Event("storage"), { key: "jwt" }));
  expect(location.replace).toHaveBeenCalledWith("/test/files/");
  expect(useAuthStore().jwt).toBe(home);
});

it("rechecks team access on a fresh proxy login for the same account", async () => {
  config.authMethod = "proxy";
  const old = token(),
    fresh = token(crypto.randomUUID()),
    next = token();
  claims.get(old)!.user.teamID = 4;
  claims.get(fresh)!.user.teamID = 0;
  claims.get(next)!.user.teamID = 4;
  parseToken(old);
  request
    .mockResolvedValueOnce(new Response(fresh))
    .mockResolvedValueOnce(new Response(next));
  await login("", "", "");
  expect(request).toHaveBeenLastCalledWith("/test/api/teams/4/switch", {
    method: "POST",
    headers: { "X-Auth": fresh },
  });
  expect(useAuthStore().user?.teamID).toBe(4);
});

it("uses the same revocation flow on timeout without recursing on 401", () => {
  parseToken(token());
  request.mockResolvedValueOnce(new Response(null, { status: 401 }));
  vi.advanceTimersByTime(60000);
  expect(request).toHaveBeenCalledTimes(1);
  expect(push).toHaveBeenCalledWith({
    path: "/login",
    query: { "logout-reason": "inactivity" },
  });
});

it("shares concurrent renewals and ignores late success after logout", async () => {
  const jwt = token();
  parseToken(jwt);
  const delayed = Promise.withResolvers<Response>();
  request.mockReturnValue(delayed.promise);
  const first = renew(jwt);
  const second = renew(jwt);
  expect(request).toHaveBeenCalledTimes(1);
  request.mockResolvedValueOnce(new Response(null, { status: 204 }));
  logout();
  delayed.resolve(new Response(token()));
  await Promise.all([first, second]);
  expect(useAuthStore().user).toBeNull();
  expect(localStorage.getItem("jwt")).toBeFalsy();
});

it("restores stored credentials on startup and follows rotation in another tab", async () => {
  localStorage.setItem("jwt", token());
  const rotated = token();
  request.mockResolvedValueOnce(new Response(rotated));
  await validateLogin();
  expect(useAuthStore().jwt).toBe(rotated);
  const next = token();
  localStorage.setItem("jwt", next);
  window.dispatchEvent(Object.assign(new Event("storage"), { key: "jwt" }));
  expect(useAuthStore().jwt).toBe(next);
  expect(push).not.toHaveBeenCalled();
});

it("does not overwrite a different session with late renewal or 401 responses", async () => {
  const jwt = token();
  parseToken(jwt);
  request.mockResolvedValueOnce(new Response(token()));
  const pending = renew(jwt);
  request.mockResolvedValueOnce(new Response(null, { status: 401 }));
  const stale = fetchURL("/api/test", {});
  const replacement = token(crypto.randomUUID(), 2);
  parseToken(replacement);
  await pending;
  await expect(stale).rejects.toMatchObject({ status: 401 });
  expect(localStorage.getItem("jwt")).toBe(replacement);
  expect(useAuthStore().jwt).toBe(replacement);
  expect(push).not.toHaveBeenCalled();
});

it("accepts a newer same-session token before processing an old 401", async () => {
  parseToken(token());
  request.mockResolvedValueOnce(new Response(null, { status: 401 }));
  const stale = fetchURL("/api/test", {});
  const next = token();
  localStorage.setItem("jwt", next);
  await expect(stale).rejects.toMatchObject({ status: 401 });
  expect(useAuthStore().jwt).toBe(next);
  expect(push).not.toHaveBeenCalled();
});

it("leaves another user's credentials untouched when an old tab signs out", () => {
  const original = token();
  parseToken(original);
  const replacement = token(crypto.randomUUID(), 2);
  localStorage.setItem("jwt", replacement);
  document.cookie = `auth=${replacement}`;
  request.mockResolvedValueOnce(new Response(null, { status: 204 }));
  logout();
  expect(request.mock.calls[0][1].headers["X-Auth"]).toBe(original);
  expect(localStorage.getItem("jwt")).toBe(replacement);
  expect(document.cookie).toBe(`auth=${replacement}`);
  expect(useAuthStore().user).toBeNull();
});

it("clears invalid credentials on 401 without issuing another request", async () => {
  parseToken(token());
  request.mockResolvedValueOnce(new Response(null, { status: 401 }));
  await expect(fetchURL("/api/test", {})).rejects.toMatchObject({
    status: 401,
  });
  expect(request).toHaveBeenCalledOnce();
  expect(push).toHaveBeenCalledOnce();
  expect(useAuthStore().user).toBeNull();
});

it("revokes another user without clearing the administrator's session", async () => {
  const jwt = token();
  parseToken(jwt);
  request.mockResolvedValueOnce(new Response(null, { status: 204 }));
  await users.revoke(2);
  expect(request).toHaveBeenCalledWith("/test/api/users/2/revoke", {
    method: "POST",
    headers: { "X-Auth": jwt },
  });
  expect(useAuthStore().jwt).toBe(jwt);
});

it("clears a server-revoked session once without renewing or posting logout", async () => {
  parseToken(token());
  request.mockResolvedValueOnce(
    new Response(null, {
      status: 204,
      headers: { "X-Session-Revoked": "true", "X-Renew-Token": "true" },
    })
  );
  await users.revoke(1);
  expect(request).toHaveBeenCalledTimes(1);
  expect(push).toHaveBeenCalledTimes(1);
  expect(useAuthStore().user).toBeNull();
});

it("honors self-update revocation even if the token rotated during the save", async () => {
  parseToken(token());
  request.mockResolvedValueOnce(
    new Response(null, {
      headers: { "X-Session-Revoked": "true" },
    })
  );
  const pending = users.update({ id: 1, password: crypto.randomUUID() }, [
    "password",
  ]);
  parseToken(token());
  await pending;
  expect(push).toHaveBeenCalledOnce();
  expect(request).toHaveBeenCalledOnce();
  expect(useAuthStore().user).toBeNull();
});

it("retains proxy redirects and noauth reloads", () => {
  config.authMethod = "proxy";
  config.logoutPage = "/signout";
  request.mockResolvedValue(new Response(null, { status: 204 }));
  parseToken(token());
  logout();
  expect(document.location.href).toBe("/signout");
  config.noAuth = true;
  config.authMethod = "noauth";
  parseToken(token());
  logout();
  expect(window.location.reload).toHaveBeenCalledOnce();
  expect(request).toHaveBeenCalledTimes(2);
});
