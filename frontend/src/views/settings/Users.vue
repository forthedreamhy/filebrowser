<template>
  <errors v-if="error" :errorCode="error.status" />
  <div class="row" v-else-if="!layoutStore.loading">
    <div class="column">
      <div class="card">
        <div class="card-title">
          <h2>{{ t("settings.users") }}</h2>
          <router-link to="/settings/users/new"
            ><button class="button">
              {{ t("buttons.new") }}
            </button></router-link
          >
        </div>

        <div class="card-content full">
          <table>
            <tr>
              <th>{{ t("settings.username") }}</th>
              <th>{{ t("settings.admin") }}</th>
              <th>{{ t("settings.scope") }}</th>
              <th></th>
              <th></th>
            </tr>

            <tr v-for="user in users" :key="user.id">
              <td>{{ user.username }}</td>
              <td>
                <i v-if="user.perm.admin" class="material-icons">done</i
                ><i v-else class="material-icons">close</i>
              </td>
              <td>{{ user.scope }}</td>
              <td class="small">
                <router-link :to="'/settings/users/' + user.id"
                  ><i class="material-icons">mode_edit</i></router-link
                >
              </td>
              <td class="small">
                <button
                  class="action"
                  :disabled="revoking"
                  :title="t('settings.revokeSessions')"
                  :aria-label="
                    t('settings.revokeSessions') + ' ' + user.username
                  "
                  @click="revokeTarget = user"
                >
                  <i class="material-icons">logout</i>
                </button>
              </td>
            </tr>
          </table>
        </div>
      </div>
    </div>
  </div>
  <base-modal v-if="revokeTarget" @closed="revokeTarget = null">
    <div
      class="card floating"
      role="alertdialog"
      aria-labelledby="revoke-message"
    >
      <div class="card-content">
        <p id="revoke-message">
          {{ t("prompts.revokeSessions", { username: revokeTarget.username }) }}
        </p>
      </div>
      <div class="card-action">
        <button
          id="focus-prompt"
          class="button button--flat button--grey"
          @click="revokeTarget = null"
        >
          {{ t("buttons.cancel") }}
        </button>
        <button class="button button--flat button--red" @click="revokeSessions">
          {{ t("settings.revokeSessions") }}
        </button>
      </div>
    </div>
  </base-modal>
</template>

<script setup lang="ts">
import { useAuthStore } from "@/stores/auth";
import { useLayoutStore } from "@/stores/layout";
import { users as api } from "@/api";
import BaseModal from "@/components/prompts/BaseModal.vue";
import Errors from "@/views/Errors.vue";
import { inject, onMounted, ref } from "vue";
import { useI18n } from "vue-i18n";
import { StatusError } from "@/api/utils";
import { logoutLocal, sameSession } from "@/utils/auth";

const error = ref<StatusError | null>(null);
const users = ref<IUser[]>([]);
const revokeTarget = ref<IUser | null>(null);
const revoking = ref(false);

const authStore = useAuthStore();
const layoutStore = useLayoutStore();
const { t } = useI18n();
const $showError = inject<IToastError>("$showError")!;
const $showSuccess = inject<IToastSuccess>("$showSuccess")!;

const revokeSessions = async () => {
  if (!revokeTarget.value || revoking.value) return;
  const { id, username } = revokeTarget.value;
  const { jwt } = authStore;
  revokeTarget.value = null;
  revoking.value = true;
  try {
    await api.revoke(id);
    if (id === authStore.user?.id && sameSession(jwt, authStore.jwt)) {
      logoutLocal();
    }
    $showSuccess(t("settings.sessionsRevoked", { username }));
  } catch (err) {
    if (err instanceof Error) $showError(err);
  } finally {
    revoking.value = false;
  }
};

onMounted(async () => {
  layoutStore.loading = true;

  try {
    users.value = await api.getAll();
  } catch (err) {
    if (err instanceof Error) {
      error.value = err;
    }
  } finally {
    layoutStore.loading = false;
  }
});
</script>
