import { fetchJSON, fetchURL } from "./utils";

export function getAll() {
  return fetchJSON<ITeam[]>("/api/teams");
}

export async function save(team: ITeam) {
  await fetchURL(team.id ? `/api/teams/${team.id}` : "/api/teams", {
    method: team.id ? "PUT" : "POST",
    body: JSON.stringify(team),
  });
}

export async function remove(id: number) {
  await fetchURL(`/api/teams/${id}`, { method: "DELETE" });
}
