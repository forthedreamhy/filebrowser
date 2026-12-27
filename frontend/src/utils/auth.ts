import { useAuthStore } from "@/stores/auth";
import router from "@/router";
import type { JwtPayload } from "jwt-decode";
import { jwtDecode } from "jwt-decode";
import { authMethod, baseURL, noAuth, logoutPage } from "./constants";
import { setSafeTimeout, StatusError } from "@/api/utils";

type Claims = JwtPayload & { user: IUser; sid?: string };
let renewal: { jwt: string; promise: Promise<void> } | undefined;

// 续签会轮换令牌，只有同一用户的同一次登录可以共享新令牌。
export function sameSession(jwt: string, other: string | null) {
  if (!jwt || !other) return false;
  if (jwt === other) return true;
  try {
    const a = jwtDecode<Claims>(jwt);
    const b = jwtDecode<Claims>(other);
    return !!a.sid && a.sid === b.sid && a.user.id === b.user.id;
  } catch {
    return false;
  }
}

export function syncStoredToken(event?: StorageEvent) {
  if (event?.key && event.key !== "jwt") return;
  const { jwt } = useAuthStore();
  const stored = localStorage.getItem("jwt");
  if (!jwt || jwt === stored) return;
  if (stored && sameSession(jwt, stored)) {
    return followRotation(jwt, stored);
  } else if (!noAuth && authMethod !== "proxy") {
    // 其他标签页已退出或切换账号，保留新账号的凭据。
    logoutLocal();
  }
}

function followRotation(jwt: string, stored: string) {
  if (
    (jwtDecode<Claims>(jwt).user.teamID ?? 0) !==
    (jwtDecode<Claims>(stored).user.teamID ?? 0)
  ) {
    // 丢弃旧目录的剪贴板、文件选择和预览状态，不在原页面替换权限。
    window.location.replace(`${baseURL}/files/`);
    return true;
  }
  parseToken(stored, false);
  return false;
}

function persistToken(token: string) {
  const secure = location.protocol === "https:" ? " Secure;" : "";
  document.cookie = `auth=${token}; Path=/; SameSite=Strict;${secure}`;
  localStorage.setItem("jwt", token);
}

export function parseToken(token: string, persist = true) {
  // falsy or malformed jwt will throw InvalidTokenError
  const data = jwtDecode<Claims>(token);

  if (persist) persistToken(token);
  window.addEventListener("storage", syncStoredToken);

  const authStore = useAuthStore();
  if (authStore.logoutTimer) {
    clearTimeout(authStore.logoutTimer);
  }
  authStore.jwt = token;
  authStore.setUser(data.user);

  // proxy auth with custom logout subject to unknown external timeout
  if (logoutPage !== "/login" && authMethod === "proxy") {
    console.warn("idle timeout disabled with proxy auth and custom logout");
    return;
  }

  const expiresAt = new Date(data.exp! * 1000);
  const timeout = expiresAt.getTime() - Date.now();
  authStore.setLogoutTimer(
    setSafeTimeout(() => {
      if (syncStoredToken()) return;
      if (authStore.jwt === token) logout("inactivity");
    }, timeout)
  );
}

export async function validateLogin() {
  try {
    const jwt = localStorage.getItem("jwt");
    if (jwt) await renew(jwt);
  } catch (error) {
    console.warn("Invalid JWT token in storage");
    throw error;
  }
}

export async function login(
  username: string,
  password: string,
  recaptcha: string
) {
  const data = { username, password, recaptcha };

  const res = await fetch(`${baseURL}/api/login`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
    },
    body: JSON.stringify(data),
  });

  const body = await res.text();

  if (res.status === 200) {
    // 代理与免登录模式每次打开页面都会重新认证。只为同一账号重新请求团队权限。
    if (noAuth || authMethod === "proxy") {
      const previous = localStorage.getItem("jwt");
      const user = jwtDecode<Claims>(body).user;
      if (previous && user.teamID !== undefined) {
        let last: IUser | undefined;
        try {
          last = jwtDecode<Claims>(previous).user;
        } catch {
          // 忽略已损坏的本地状态。
        }
        if (last?.id === user.id && last.teamID) {
          const response = await requestTeam(body, last.teamID);
          if (response.ok) {
            parseToken(await response.text());
            return;
          }
          window.history.replaceState(null, "", `${baseURL}/files/`);
        }
      }
    }
    parseToken(body);
  } else {
    throw new StatusError(
      body || `${res.status} ${res.statusText}`,
      res.status
    );
  }
}

function requestTeam(jwt: string, id: number) {
  return fetch(`${baseURL}/api/teams/${id}/switch`, {
    method: "POST",
    headers: { "X-Auth": jwt },
  });
}

export async function switchTeam(id: number) {
  const { jwt } = useAuthStore();
  if (!jwt) return;
  const response = await requestTeam(jwt, id);
  const body = await response.text();
  const stored = localStorage.getItem("jwt");
  if (!sameSession(jwt, stored) || !sameSession(jwt, useAuthStore().jwt))
    return;
  if (!response.ok) {
    if (response.status === 401 && !syncStoredToken()) logoutLocal();
    throw new StatusError(body, response.status);
  }
  renewal = undefined;
  persistToken(body);
  window.location.replace(`${baseURL}/files/`);
}

export async function renew(jwt: string) {
  if (!jwt) return;
  if (renewal?.jwt === jwt) return renewal.promise;
  const promise = requestRenewal(jwt);
  renewal = { jwt, promise };
  try {
    await promise;
  } finally {
    if (renewal?.promise === promise) renewal = undefined;
  }
}

async function requestRenewal(jwt: string) {
  const res = await fetch(`${baseURL}/api/renew`, {
    method: "POST",
    headers: {
      "X-Auth": jwt,
    },
  });

  const body = await res.text();

  // 续签期间可能已退出、切换账号，或由另一标签页完成了续签。
  if (renewal?.jwt !== jwt) return;
  const stored = localStorage.getItem("jwt");
  if (stored !== jwt) {
    if (stored && sameSession(jwt, stored)) {
      followRotation(jwt, stored);
      return;
    }
    // 自动登录模式下，每个标签页可能拥有独立会话。
    if ((!noAuth && authMethod !== "proxy") || useAuthStore().jwt !== jwt)
      return;
  }

  if (res.status === 200) {
    parseToken(body, stored === jwt);
  } else {
    if (res.status === 401) {
      if (useAuthStore().jwt === jwt) logoutLocal();
      else clearStoredToken();
    }
    throw new StatusError(
      body || `${res.status} ${res.statusText}`,
      res.status
    );
  }
}

export async function signup(username: string, password: string) {
  const data = { username, password };

  const res = await fetch(`${baseURL}/api/signup`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
    },
    body: JSON.stringify(data),
  });

  if (res.status !== 200) {
    const body = await res.text();
    throw new StatusError(
      body || `${res.status} ${res.statusText}`,
      res.status
    );
  }
}

export function logout(reason?: string) {
  const { jwt } = useAuthStore();
  const stored = localStorage.getItem("jwt");
  if (jwt) {
    // 不走自动续签和 401 处理，跳转到代理退出页后也允许请求完成。
    void fetch(`${baseURL}/api/logout`, {
      method: "POST",
      headers: { "X-Auth": stored && sameSession(jwt, stored) ? stored : jwt },
      keepalive: true,
    }).catch(() => {
      // 离线时仍立即清除本地会话。
    });
  }
  logoutLocal(reason);
}

function clearStoredToken() {
  document.cookie = "auth=; Max-Age=0; Path=/; SameSite=Strict;";
  localStorage.setItem("jwt", "");
}

export function logoutLocal(reason?: string) {
  const authStore = useAuthStore();
  renewal = undefined;
  window.removeEventListener("storage", syncStoredToken);
  if (authStore.logoutTimer) clearTimeout(authStore.logoutTimer);
  const stored = localStorage.getItem("jwt");
  if (!stored || sameSession(authStore.jwt, stored)) {
    clearStoredToken();
  }
  authStore.clearUser();

  if (noAuth) {
    window.location.reload();
  } else if (logoutPage !== "/login") {
    document.location.href = `${logoutPage}`;
  } else {
    if (typeof reason === "string" && reason.trim() !== "") {
      router.push({
        path: "/login",
        query: { "logout-reason": reason },
      });
    } else {
      router.push({
        path: "/login",
      });
    }
  }
}
