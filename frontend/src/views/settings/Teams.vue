<template>
  <errors v-if="error" :errorCode="error.status" />
  <div v-else-if="!layoutStore.loading" class="card">
    <div class="card-title">
      <h2>
        {{
          draft
            ? t(draft.id ? "settings.editTeam" : "settings.newTeam")
            : t("settings.teamManagement")
        }}
      </h2>
      <button
        v-if="enabled && !draft"
        class="button"
        :disabled="busy"
        @click="edit()"
      >
        {{ t("settings.newTeam") }}
      </button>
    </div>

    <div v-if="!enabled" class="card-content">
      <p>{{ t("settings.enableTeams") }}</p>
      <router-link class="link" to="/settings/global">
        {{ t("settings.globalSettings") }}
      </router-link>
    </div>

    <form v-else-if="draft" @submit.prevent="save">
      <div class="team-fields">
        <label>
          {{ t("settings.teamName") }}
          <input
            class="input input--block"
            v-model.trim="draft.name"
            required
          />
        </label>
        <label>
          {{ t("settings.teamDirectory") }}
          <input
            class="input input--block"
            v-model.trim="draft.scope"
            aria-describedby="team-directory-help"
            placeholder="/teams/design"
            required
          />
        </label>
      </div>
      <p class="small" id="team-directory-help">
        {{ t("settings.teamDirectoryHelp") }}
      </p>
      <h3>{{ t("settings.teamMembers") }}</h3>
      <p class="small">{{ t("settings.teamMemberHelp") }}</p>
      <div class="team-members">
        <div v-for="member in members" :key="member.userID" class="member-row">
          <label>
            <input type="checkbox" v-model="member.selected" />
            {{ member.username }}
          </label>
          <label v-if="member.selected">
            <input
              type="checkbox"
              v-model="member.readOnly"
              :aria-label="member.username + ' ' + t('settings.readOnly')"
            />
            {{ t("settings.readOnly") }}
          </label>
        </div>
      </div>
      <div class="card-action">
        <button
          type="button"
          class="button button--flat button--grey"
          :disabled="busy"
          @click="draft = null"
        >
          {{ t("buttons.cancel") }}
        </button>
        <button class="button" :disabled="busy || !draft.name || !draft.scope">
          {{ t("buttons.save") }}
        </button>
      </div>
    </form>

    <div v-else-if="!teams.length" class="card-content">
      {{ t("settings.noTeams") }}
    </div>
    <div v-else class="card-content full">
      <table>
        <thead>
          <tr>
            <th>{{ t("settings.teamName") }}</th>
            <th>{{ t("settings.teamDirectory") }}</th>
            <th>{{ t("settings.teamMembers") }}</th>
            <th colspan="2"></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="team in teams" :key="team.id">
            <td>{{ team.name }}</td>
            <td>{{ team.scope }}</td>
            <td>{{ team.members?.length ?? 0 }}</td>
            <td class="small">
              <button
                class="action"
                :disabled="busy"
                :title="t('settings.editTeam')"
                :aria-label="t('settings.editTeam') + ' ' + team.name"
                @click="edit(team)"
              >
                <i class="material-icons">mode_edit</i>
              </button>
            </td>
            <td class="small">
              <button
                class="action"
                :disabled="busy"
                :title="t('settings.removeTeam')"
                :aria-label="t('settings.removeTeam') + ' ' + team.name"
                @click="toRemove = team"
              >
                <i class="material-icons">delete</i>
              </button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>

  <base-modal v-if="toRemove" @closed="toRemove = null">
    <div class="card floating" role="alertdialog" aria-labelledby="remove-team">
      <div class="card-content">
        <p id="remove-team">
          {{ t("prompts.removeTeam", { name: toRemove.name }) }}
        </p>
      </div>
      <div class="card-action">
        <button
          class="button button--flat button--grey"
          id="focus-prompt"
          @click="toRemove = null"
        >
          {{ t("buttons.cancel") }}
        </button>
        <button class="button button--flat button--red" @click="remove">
          {{ t("settings.removeTeam") }}
        </button>
      </div>
    </div>
  </base-modal>
</template>

<script setup lang="ts">
import { inject, onMounted, ref } from "vue";
import { useI18n } from "vue-i18n";
import { settings, teams as api, users } from "@/api";
import { StatusError } from "@/api/utils";
import { useAuthStore } from "@/stores/auth";
import { useLayoutStore } from "@/stores/layout";
import BaseModal from "@/components/prompts/BaseModal.vue";
import Errors from "@/views/Errors.vue";

const { t } = useI18n();
const authStore = useAuthStore();
const layoutStore = useLayoutStore();
const $showSuccess = inject<IToastSuccess>("$showSuccess")!;
const $showError = inject<IToastError>("$showError")!;

const error = ref<StatusError | null>(null);
const enabled = ref(false);
const busy = ref(false);
const teams = ref<ITeam[]>([]);
const accounts = ref<IUser[]>([]);
const toRemove = ref<ITeam | null>(null);
const draft = ref<Pick<ITeam, "id" | "name" | "scope"> | null>(null);
const members = ref<
  Array<{
    userID: number;
    username: string;
    selected: boolean;
    readOnly: boolean;
  }>
>([]);

onMounted(async () => {
  layoutStore.loading = true;
  try {
    enabled.value = (await settings.get()).teamIsolation;
    if (!enabled.value) return;
    [teams.value, accounts.value] = await Promise.all([
      api.getAll(),
      users.getAll(),
    ]);
  } catch (err) {
    if (err instanceof Error) error.value = err;
  } finally {
    layoutStore.loading = false;
  }
});

const edit = (team?: ITeam) => {
  draft.value = {
    id: team?.id ?? 0,
    name: team?.name ?? "",
    scope: team?.scope ?? "",
  };
  const selected = new Map(team?.members?.map((m) => [m.userID, m.readOnly]));
  members.value = accounts.value.map(({ id, username }) => ({
    userID: id,
    username,
    selected: selected.has(id),
    readOnly: selected.get(id) ?? false,
  }));
};

const save = async () => {
  if (busy.value || !draft.value) return;
  busy.value = true;
  try {
    await api.save({
      ...draft.value,
      members: members.value
        .filter((m) => m.selected)
        .map(({ userID, readOnly }) => ({ userID, readOnly })),
    });
    draft.value = null;
    $showSuccess(t("settings.teamSaved"));
    if (authStore.isLoggedIn) teams.value = await api.getAll();
  } catch (err) {
    if (err instanceof StatusError && err.status === 409) {
      $showError(t("errors.teamExists"), false);
    } else if (
      err instanceof StatusError &&
      err.status === 400 &&
      err.message.includes("invalid team")
    ) {
      const key = err.message.includes("invalid team scope")
        ? "errors.invalidTeamDirectory"
        : "errors.invalidTeam";
      $showError(t(key), false);
    } else if (err instanceof Error) {
      $showError(err);
    }
  } finally {
    busy.value = false;
  }
};

const remove = async () => {
  if (busy.value || !toRemove.value) return;
  const { id } = toRemove.value;
  toRemove.value = null;
  busy.value = true;
  try {
    await api.remove(id);
    teams.value = teams.value.filter((team) => team.id !== id);
    $showSuccess(t("settings.teamRemoved"));
  } catch (err) {
    if (err instanceof Error) $showError(err);
  } finally {
    busy.value = false;
  }
};
</script>

<style scoped>
form {
  padding: 1em;
}

.team-fields {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 18rem), 1fr));
  gap: 1em;
}

.team-fields input {
  margin-top: 0.4em;
}

.team-members {
  max-height: 40vh;
  overflow: auto;
}

.member-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 1em;
  padding: 0.75em 0;
  border-bottom: 1px solid var(--divider);
}

.member-row label:first-child,
td {
  overflow-wrap: anywhere;
}

.member-row label:nth-child(2) {
  white-space: nowrap;
}

th {
  white-space: nowrap;
}

form .card-action {
  padding-top: 1.5em;
}
</style>
