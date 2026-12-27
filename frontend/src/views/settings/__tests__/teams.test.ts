import { afterEach, beforeEach, expect, it, vi } from "vitest";
import Teams from "@/views/settings/Teams.vue";

const { mounted, showError } = vi.hoisted(() => ({
  mounted: vi.fn(),
  showError: vi.fn(),
}));
vi.mock("vue", async (importOriginal) => ({
  ...(await importOriginal<typeof import("vue")>()),
  inject: (key: string) => (key === "$showError" ? showError : vi.fn()),
  onMounted: mounted,
  useSSRContext: () => ({ modules: new Set() }),
}));
vi.mock("vue-i18n", () => ({ useI18n: () => ({ t: (key: string) => key }) }));
vi.mock("@/utils/constants", () => ({ baseURL: "" }));
vi.mock("@/utils/auth", () => ({}));
vi.mock("@/stores/auth", () => ({
  useAuthStore: () => ({ isLoggedIn: true, jwt: "" }),
}));
vi.mock("@/stores/layout", () => ({ useLayoutStore: () => ({}) }));
vi.mock("@/views/Errors.vue", () => ({ default: {} }));
vi.mock("@/api", async () => ({
  teams: await import("@/api/teams"),
  users: await import("@/api/users"),
  settings: await import("@/api/settings"),
}));

const request = vi.fn();
const team = {
  id: 4,
  name: "Design",
  scope: "/teams/design",
  members: [{ userID: 7, readOnly: true }],
};

beforeEach(() => {
  vi.clearAllMocks();
  vi.stubGlobal("fetch", request);
  request.mockImplementation((url, opts) => {
    if (url === "/api/settings") return Response.json({ teamIsolation: true });
    if (url === "/api/users") {
      return Response.json([
        { id: 7, username: "Alex" },
        { id: 8, username: "Sam" },
      ]);
    }
    if (url === "/api/teams" && !opts.method) return Response.json([team]);
    return new Response(null, { status: 204 });
  });
});

afterEach(() => vi.unstubAllGlobals());

async function setup() {
  const page = (Teams as any).setup({}, { expose: vi.fn() });
  await mounted.mock.calls[0][0]();
  return page;
}

it("skips team and user requests until isolation is enabled", async () => {
  request.mockResolvedValueOnce(Response.json({ teamIsolation: false }));
  const page = await setup();
  expect(page.enabled.value).toBe(false);
  expect(request).toHaveBeenCalledOnce();
});

it("creates another team with an existing member without changing their other roles", async () => {
  const page = await setup();
  page.edit();
  page.draft.value.name = "Support";
  page.draft.value.scope = "/teams/support";
  page.members.value[0].selected = true;
  await page.save();
  const [url, opts] = request.mock.calls[3];
  expect([url, opts.method]).toEqual(["/api/teams", "POST"]);
  expect(JSON.parse(opts.body)).toEqual({
    id: 0,
    name: "Support",
    scope: "/teams/support",
    members: [{ userID: 7, readOnly: false }],
  });
  expect(page.teams.value[0]).toEqual(team);
});

it("updates membership and read-only access only on save", async () => {
  const page = await setup();
  page.edit(page.teams.value[0]);
  const [alex, sam] = page.members.value;
  expect(alex.readOnly).toBe(true);
  alex.selected = false;
  sam.selected = sam.readOnly = true;
  expect(page.teams.value[0]).toEqual(team);
  await page.save();
  const [url, opts] = request.mock.calls[3];
  expect([url, opts.method]).toEqual(["/api/teams/4", "PUT"]);
  expect(JSON.parse(opts.body)).toEqual({
    ...team,
    members: [{ userID: 8, readOnly: true }],
  });
});

it("only deletes a confirmed team configuration", async () => {
  const page = await setup();
  await page.remove();
  expect(request).toHaveBeenCalledTimes(3);
  page.toRemove.value = team;
  await page.remove();
  expect(request).toHaveBeenLastCalledWith(
    "/api/teams/4",
    expect.objectContaining({ method: "DELETE" })
  );
  expect(page.teams.value).toEqual([]);
});

it.each([
  [400, "400 Bad Request (invalid team scope)", "errors.invalidTeamDirectory"],
  [400, "invalid team", "errors.invalidTeam"],
  [409, "Conflict", "errors.teamExists"],
])("keeps the draft after %s %s", async (status, message, key) => {
  const page = await setup();
  page.edit(team);
  request.mockResolvedValueOnce(new Response(message, { status }));
  await page.save();
  expect(showError).toHaveBeenCalledWith(key, false);
  expect(page.draft.value.name).toBe(team.name);
  expect(page.busy.value).toBe(false);
});
