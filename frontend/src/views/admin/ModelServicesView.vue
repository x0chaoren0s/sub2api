<template>
  <AppLayout>
    <div class="space-y-5">
      <header class="border-b border-gray-200 pb-4 dark:border-dark-700">
        <h1 class="text-xl font-semibold text-gray-900 dark:text-white">{{ t('admin.modelServices.title') }}</h1>
        <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">{{ t('admin.modelServices.description') }}</p>
      </header>

      <nav class="flex flex-wrap gap-2" :aria-label="t('admin.modelServices.purpose')">
        <RouterLink
          to="/admin/model-services"
          class="service-category"
          :class="{ 'service-category-active': !route.params.kind }"
          :aria-current="!route.params.kind ? 'page' : undefined"
        >{{ t('admin.modelServices.overview') }}</RouterLink>
        <RouterLink
          v-for="kind in MODEL_SERVICE_KINDS"
          :key="kind"
          :to="`/admin/model-services/${kind}`"
          class="service-category"
          :class="{ 'service-category-active': activeKind === kind }"
          :aria-current="activeKind === kind ? 'page' : undefined"
        >
          {{ t(`admin.modelServices.kinds.${kind}`) }}
          <span class="tabular-nums text-xs opacity-75">{{ counts[kind] ?? 0 }}</span>
        </RouterLink>
      </nav>

      <form class="flex flex-wrap items-end gap-3" @submit.prevent="applyFilters">
        <label class="min-w-48 flex-1 text-xs font-medium text-gray-600 dark:text-gray-300">
          {{ t('admin.modelServices.search') }}
          <input v-model="search" name="search" class="input mt-1 w-full" maxlength="512" :placeholder="t('admin.modelServices.searchPlaceholder')" />
        </label>
        <div class="w-64 text-xs font-medium text-gray-600 dark:text-gray-300">
          <label for="model-services-account">{{ t('admin.modelServices.account') }}</label>
          <Select
            id="model-services-account" :model-value="accountID" class="mt-1"
            @update:model-value="accountID = String($event ?? '')"
            :options="accountOptions" :searchable="true" remote :loading="accountsLoading"
            :aria-label="t('admin.modelServices.account')" :search-placeholder="t('admin.modelServices.accountSearch')"
            @search="loadAccounts"
          />
        </div>
        <label class="w-44 text-xs font-medium text-gray-600 dark:text-gray-300">
          {{ t('admin.modelServices.group') }}
          <select v-model="groupID" name="group_id" class="input mt-1 w-full">
            <option value="">{{ t('admin.modelServices.allGroups') }}</option>
            <option v-for="group in groups" :key="group.id" :value="String(group.id)">{{ group.name }}</option>
          </select>
        </label>
        <label class="w-40 text-xs font-medium text-gray-600 dark:text-gray-300">
          {{ t('admin.modelServices.status') }}
          <select v-model="status" name="status" class="input mt-1 w-full">
            <option value="">{{ t('admin.modelServices.allStatuses') }}</option>
            <option value="integrated">{{ t('admin.modelServices.integrated') }}</option>
            <option value="discovered_only">{{ t('admin.modelServices.discovered_only') }}</option>
          </select>
        </label>
        <label class="flex items-center gap-2 pb-3 text-sm text-gray-600 dark:text-gray-300">
          <input v-model="includeHidden" name="include_hidden" type="checkbox" class="rounded" @change="applyFilters" />
          {{ t('admin.modelServices.showHidden') }}
        </label>
        <button type="submit" class="btn btn-primary" :disabled="loading">{{ t('admin.modelServices.apply') }}</button>
        <button type="button" class="btn btn-secondary" @click="resetFilters">{{ t('admin.modelServices.reset') }}</button>
      </form>

      <div class="space-y-1 text-xs text-gray-500 dark:text-gray-400">
        <p>{{ t('admin.modelServices.snapshotHint') }}</p>
        <p>{{ t('admin.modelServices.statusHint') }}</p>
        <p>{{ t('admin.modelServices.pricingHint') }}</p>
        <p>{{ t('admin.modelServices.visibilityHint') }}</p>
      </div>
      <div v-if="error" role="alert" class="rounded-lg border border-red-200 bg-red-50 p-3 text-sm text-red-700 dark:border-red-800 dark:bg-red-900/20 dark:text-red-300">{{ error }}</div>
      <div v-if="loading" class="flex justify-center py-12"><LoadingSpinner /></div>
      <div v-else-if="!rows.length" class="rounded-xl border border-dashed border-gray-300 px-5 py-12 text-center dark:border-dark-600">
        <p class="font-medium text-gray-800 dark:text-gray-200">{{ t('admin.modelServices.empty') }}</p>
        <p class="mt-2 text-sm text-gray-500">{{ t('admin.modelServices.emptyHint') }}</p>
        <p v-if="activeKind === 'images' || activeKind === 'tts'" class="mt-3 text-sm text-gray-500">{{ t('admin.modelServices.mediaSetupHint') }}</p>
        <RouterLink to="/admin/accounts" class="btn btn-secondary mt-4">{{ t(activeKind === 'images' ? 'admin.modelServices.configureImages' : activeKind === 'tts' ? 'admin.modelServices.configureSpeech' : 'admin.modelServices.manageAccounts') }}</RouterLink>
      </div>
      <div v-else class="overflow-x-auto rounded-xl border border-gray-200 bg-white dark:border-dark-700 dark:bg-dark-800">
        <table class="w-full text-left text-sm">
          <thead class="bg-gray-50 text-xs text-gray-500 dark:bg-dark-900 dark:text-gray-400">
            <tr>
              <th class="px-4 py-3">{{ t('admin.modelServices.model') }} / {{ t('admin.modelServices.account') }}</th>
              <th class="px-4 py-3">{{ t('admin.modelServices.purpose') }} / {{ t('admin.modelServices.status') }}</th>
              <th class="px-4 py-3">{{ t('admin.modelServices.input') }} / {{ t('admin.modelServices.output') }}</th>
              <th class="px-4 py-3">{{ t('admin.modelServices.endpoints') }}</th>
              <th class="px-4 py-3">{{ t('admin.modelServices.limits') }}</th>
              <th class="px-4 py-3">{{ t('admin.modelServices.syncedAt') }} / {{ t('admin.modelServices.history') }}</th>
              <th class="px-4 py-3">{{ t('admin.modelServices.actions') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-gray-100 dark:divide-dark-700">
            <tr v-for="row in rows" :key="rowKey(row)" class="align-top">
              <td class="min-w-52 max-w-72 px-4 py-4">
                <div class="break-words font-medium text-gray-900 dark:text-white">{{ row.model_id || t('admin.modelServices.nativeOperation') }}</div>
                <span v-if="row.hidden" class="mt-1 inline-block rounded bg-gray-100 px-2 py-1 text-xs text-gray-500 dark:bg-dark-700">{{ t('admin.modelServices.hidden') }}</span>
                <div v-if="row.metadata.display_name && row.metadata.display_name !== row.model_id" class="mt-1 text-xs text-gray-500">{{ row.metadata.display_name }}</div>
                <div class="mt-2 text-xs text-gray-600 dark:text-gray-300">{{ row.account_name }} <span class="text-gray-400">#{{ row.account_id }}</span></div>
                <div class="mt-1 text-xs text-gray-500">{{ row.platform }}</div>
              </td>
              <td class="min-w-48 px-4 py-4">
                <div class="flex flex-wrap gap-1.5">
                  <span v-for="kind in row.service_kinds ?? []" :key="kind" class="rounded bg-gray-100 px-2 py-1 text-xs dark:bg-dark-700">
                    {{ kindLabel(kind) }}
                    <span v-if="row.service_statuses?.[kind]" :class="statusClass(row.service_statuses[kind].integration_status)">
                      · {{ t(`admin.modelServices.${row.service_statuses[kind].integration_status}`) }}
                    </span>
                    <span v-if="row.service_statuses?.[kind]?.blocking_reason" class="mt-1 block text-amber-700 dark:text-amber-300">
                      {{ blockingLabel(row.service_statuses[kind].blocking_reason!) }}
                    </span>
                  </span>
                </div>
                <div class="mt-2 text-xs" :class="statusClass(row.integration_status)">{{ t(`admin.modelServices.${row.integration_status}`) }}</div>
                <p v-if="row.blocking_reason" class="mt-1 max-w-56 break-words text-xs text-amber-700 dark:text-amber-300">{{ blockingLabel(row.blocking_reason) }}</p>
                <p v-if="row.classification_source" class="mt-2 text-xs text-gray-500">{{ t('admin.modelServices.classificationSource', { source: row.classification_source }) }}</p>
              </td>
              <td class="min-w-36 px-4 py-4 text-xs">
                <div><span class="text-gray-500">{{ t('admin.modelServices.input') }}: </span>{{ modalitiesLabel(row.input_modalities) }}</div>
                <div class="mt-2"><span class="text-gray-500">{{ t('admin.modelServices.output') }}: </span>{{ modalitiesLabel(row.output_modalities) }}</div>
              </td>
              <td class="min-w-56 px-4 py-4 text-xs">
                <div class="text-gray-500">{{ t('admin.modelServices.declaredEndpoints') }}</div>
                <div v-for="endpoint in row.declared_endpoints ?? []" :key="`declared-${endpoint}`" class="mt-1 break-all">{{ endpoint }}</div>
                <div v-if="!row.declared_endpoints?.length" class="mt-1 text-gray-400">{{ t('admin.modelServices.undeclared') }}</div>
                <div class="mt-3 text-gray-500">{{ t('admin.modelServices.supportedEndpoints') }}</div>
                <div v-for="endpoint in row.supported_endpoints ?? []" :key="`supported-${endpoint}`" class="mt-1 break-all text-teal-700 dark:text-teal-300">{{ endpoint }}</div>
                <div v-if="!row.supported_endpoints?.length" class="mt-1 text-gray-400">{{ t(row.supported_endpoints == null ? 'admin.modelServices.undeclared' : 'admin.modelServices.noEndpoints') }}</div>
              </td>
              <td class="min-w-48 px-4 py-4 text-xs" :title="t('admin.modelServices.pricingHint')">
                <div v-for="limit in limits(row)" :key="limit" class="mb-1 tabular-nums">{{ limit }}</div>
                <div v-if="row.metadata.credit_multiplier" class="mt-2">{{ t('admin.modelServices.multiplier', { value: row.metadata.credit_multiplier }) }}</div>
                <div v-for="label in row.metadata.pricing_labels ?? []" :key="label" class="mt-1 text-teal-700 dark:text-teal-300">{{ label === 'free_quota' ? t('admin.modelServices.freeQuota') : label }}</div>
                <span v-if="!limits(row).length && !row.metadata.credit_multiplier && !row.metadata.pricing_labels?.length" class="text-gray-400">{{ t('admin.modelServices.undeclared') }}</span>
              </td>
              <td class="min-w-52 px-4 py-4 text-xs">
                <time v-if="row.synced_at" :datetime="row.synced_at">{{ displayTime(row.synced_at) }}</time>
                <span v-else class="text-gray-400">{{ t('admin.modelServices.undeclared') }}</span>
                <div class="mt-3 text-gray-500">{{ t('admin.modelServices.history') }}</div>
                <template v-if="row.last_call">
                  <div class="mt-1" :class="row.last_call.status === 'success' ? 'text-teal-700 dark:text-teal-300' : 'text-red-600 dark:text-red-300'">{{ t(row.last_call.status === 'success' ? 'admin.modelServices.historySuccess' : 'admin.modelServices.historyFailure') }}</div>
                  <time class="mt-1 block" :datetime="row.last_call.at">{{ displayTime(row.last_call.at) }}</time>
                  <div class="mt-1 break-all text-gray-500">{{ row.last_call.endpoint }}</div>
                  <p v-if="row.last_call.message" class="mt-1 max-w-56 break-words text-gray-500">{{ row.last_call.message }}</p>
                </template>
                <span v-else class="mt-1 block text-gray-400">{{ t('admin.modelServices.unverified') }}</span>
              </td>
              <td class="px-4 py-4">
                <div class="flex flex-col items-start gap-2 whitespace-nowrap">
                  <button v-if="row.model_id && (row.hidden || row.enabled === false)" type="button" class="btn btn-secondary btn-sm" :disabled="saving.has(rowKey(row))" @click="setModelEnabled(row, true)">{{ t('admin.modelServices.enable') }}</button>
                  <button v-if="row.model_id && !row.hidden" type="button" class="text-xs text-gray-500 hover:underline disabled:opacity-50" :disabled="saving.has(rowKey(row))" @click="setModelEnabled(row, false)">{{ t('admin.modelServices.hide') }}</button>
                  <button type="button" class="btn btn-secondary btn-sm" :disabled="syncing.has(row.account_id)" @click="syncAccount(row.account_id)">{{ t(syncing.has(row.account_id) ? 'admin.modelServices.syncing' : 'admin.modelServices.sync') }}</button>
                  <button type="button" class="text-xs text-primary-700 hover:underline disabled:opacity-50 dark:text-primary-300" :disabled="editing" @click="editAccount(row.account_id)">{{ t('admin.modelServices.editAccount') }}</button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <Pagination :total="total" :page="page" :page-size="pageSize" @update:page="changePage" @update:page-size="changePageSize" />
    </div>
    <EditAccountModal :show="showEdit" :account="editTarget" :groups="groups" :proxies="proxies" @close="showEdit = false" @updated="accountUpdated" />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import type { ModelServiceIntegrationStatus, ModelServiceRow } from '@/api/admin/modelServices'
import AppLayout from '@/components/layout/AppLayout.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import Pagination from '@/components/common/Pagination.vue'
import Select from '@/components/common/Select.vue'
import EditAccountModal from '@/components/account/EditAccountModal.vue'
import { MODEL_SERVICE_KINDS } from '@/constants/modelServices'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { formatDateTime } from '@/utils/format'
import type { Account, AdminGroup, Proxy } from '@/types'

const { t, te } = useI18n()
const route = useRoute()
const appStore = useAppStore()
const rows = ref<ModelServiceRow[]>([])
const counts = ref<Record<string, number>>({})
const groups = ref<AdminGroup[]>([])
const proxies = ref<Proxy[]>([])
const loading = ref(false)
const error = ref('')
const search = ref('')
const accountID = ref('')
const accounts = ref<Array<{ id: number; name: string }>>([])
const selectedAccount = ref<{ id: number; name: string } | null>(null)
const accountsLoading = ref(false)
let accountRequestID = 0
const groupID = ref('')
const status = ref<ModelServiceIntegrationStatus | ''>('')
const includeHidden = ref(false)
const page = ref(1)
const pageSize = ref(20)
const total = ref(0)
const syncing = ref(new Set<number>())
const saving = ref(new Set<string>())
const editing = ref(false)
const showEdit = ref(false)
const editTarget = ref<Account | null>(null)
let requestID = 0
const activeKind = computed(() => typeof route.params.kind === 'string' ? route.params.kind : '')
const accountOptions = computed(() => {
  const items = [...accounts.value]
  if (selectedAccount.value && !items.some(account => account.id === selectedAccount.value!.id)) items.unshift(selectedAccount.value)
  return [
    { value: '', label: t('admin.modelServices.allAccounts') },
    ...items.map(account => ({ value: String(account.id), label: `${account.name} (#${account.id})` }))
  ]
})
watch(accountID, value => {
  selectedAccount.value = accounts.value.find(account => String(account.id) === value) ?? (value ? selectedAccount.value : null)
})

async function loadAccounts(query = '') {
  const id = ++accountRequestID
  accountsLoading.value = true
  try {
    const result = await adminAPI.accounts.list(1, 50, { lite: 'true', search: query.trim() || undefined })
    if (id === accountRequestID) accounts.value = result.items.map(account => ({ id: account.id, name: account.name }))
  } catch (err) {
    if (id === accountRequestID) appStore.showError(extractApiErrorMessage(err, t('admin.modelServices.loadAccountsFailed')))
  } finally {
    if (id === accountRequestID) accountsLoading.value = false
  }
}

const kindLabel = (kind: string) => {
  const key = `admin.modelServices.kinds.${kind}`
  return te(key) ? t(key) : kind
}
const modalitiesLabel = (values: string[] | null) => values?.length
  ? values.map(value => {
    const key = `admin.accounts.modelCapabilities.modality.${value}`
    return te(key) ? t(key) : value
  }).join(', ')
  : t('admin.modelServices.undeclared')
const blockingLabel = (reason: string) => {
  const key = `admin.modelServices.blocking.${reason}`
  return te(key) ? t(key) : reason
}
const statusClass = (value: string) => value === 'integrated'
  ? 'text-teal-700 dark:text-teal-300'
  : 'text-amber-700 dark:text-amber-300'
const displayTime = (value: string) => Number.isNaN(Date.parse(value)) ? value : formatDateTime(new Date(value))
const rowKey = (row: ModelServiceRow) => JSON.stringify([row.account_id, row.model_id, row.service_kinds, row.declared_endpoints, row.supported_endpoints])
const limits = (row: ModelServiceRow) => [
  ['context', row.metadata.context_window], ['maxContext', row.metadata.max_context_window],
  ['maxInput', row.metadata.max_input_tokens], ['maxOutput', row.metadata.max_output_tokens]
].filter(([, value]) => typeof value === 'number' && value > 0)
  .map(([key, value]) => t(`admin.modelServices.${key}`, { value: String(value) }))

async function load(background = false) {
  const id = ++requestID
  error.value = ''
  if (activeKind.value && !MODEL_SERVICE_KINDS.some(kind => kind === activeKind.value)) {
    error.value = t('admin.modelServices.invalidKind')
    rows.value = []
    counts.value = {}
    total.value = 0
    loading.value = false
    return
  }
  if (!background) loading.value = true
  try {
    const result = await adminAPI.modelServices.list({
      service_kind: activeKind.value || undefined,
      account_id: accountID.value ? Number(accountID.value) : undefined,
      group_id: groupID.value ? Number(groupID.value) : undefined,
      search: search.value.trim() || undefined,
      status: status.value || undefined,
      include_hidden: includeHidden.value || undefined,
      page: page.value,
      page_size: pageSize.value
    })
    if (id !== requestID) return
    const lastPage = Math.max(1, Math.ceil(result.total / pageSize.value))
    if (background && page.value > lastPage) {
      page.value = lastPage
      await load(true)
      return
    }
    rows.value = result.items
    counts.value = result.counts
    total.value = result.total
  } catch (err) {
    if (id !== requestID) return
    if (!background) {
      rows.value = []
      counts.value = {}
      total.value = 0
    }
    error.value = extractApiErrorMessage(err, t('admin.modelServices.loadFailed'))
  } finally {
    if (id === requestID) loading.value = false
  }
}
function applyFilters() {
  page.value = 1
  void load()
}
function resetFilters() {
  search.value = ''
  accountID.value = ''
  groupID.value = ''
  status.value = ''
  includeHidden.value = false
  applyFilters()
}
function changePage(value: number) {
  page.value = value
  void load()
}
function changePageSize(value: number) {
  pageSize.value = Math.min(value, 200)
  applyFilters()
}
async function syncAccount(id: number) {
  if (syncing.value.has(id)) return
  syncing.value.add(id)
  try {
    const result = await adminAPI.accounts.syncUpstreamModels(id)
    appStore.showSuccess(t('admin.modelServices.syncSuccess'))
    for (const warning of result.warnings ?? []) appStore.showWarning(warning.message)
    await load()
  } catch (err) {
    error.value = extractApiErrorMessage(err, t('admin.accounts.syncUpstreamModelsFailed'))
    appStore.showError(error.value)
  } finally {
    syncing.value.delete(id)
  }
}
async function setModelEnabled(row: ModelServiceRow, enabled: boolean) {
  const key = rowKey(row)
  if (saving.value.has(key)) return
  saving.value.add(key)
  error.value = ''
  try {
    await adminAPI.modelServices.setEnabled(row.account_id, row.model_id, enabled)
    appStore.showSuccess(t(enabled ? 'admin.modelServices.enableSuccess' : 'admin.modelServices.hideSuccess'))
    await load(true)
  } catch (err) {
    error.value = extractApiErrorMessage(err, t('admin.modelServices.saveFailed'))
    appStore.showError(error.value)
  } finally {
    saving.value.delete(key)
  }
}
async function editAccount(id: number) {
  if (editing.value) return
  editing.value = true
  try {
    const [account, proxyList] = await Promise.all([
      adminAPI.accounts.getById(id), adminAPI.proxies.getAll()
    ])
    editTarget.value = account
    proxies.value = proxyList
    showEdit.value = true
  } catch (err) {
    error.value = extractApiErrorMessage(err, t('admin.modelServices.editFailed'))
  } finally {
    editing.value = false
  }
}
function accountUpdated() {
  showEdit.value = false
  void load()
}
watch(activeKind, () => { applyFilters() }, { immediate: true })
onMounted(async () => {
  void loadAccounts()
  try {
    groups.value = await adminAPI.groups.getAllIncludingInactive()
  } catch (err) {
    appStore.showError(extractApiErrorMessage(err, t('admin.modelServices.loadFailed')))
  }
})
</script>

<style scoped>
.service-category {
  @apply inline-flex items-center gap-2 rounded-lg border border-gray-200 bg-white px-3 py-2 text-sm text-gray-600 transition-colors hover:border-primary-300 hover:text-primary-700 focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500 dark:border-dark-700 dark:bg-dark-800 dark:text-gray-300;
}
.service-category-active {
  @apply border-primary-500 bg-primary-50 font-medium text-primary-800 dark:border-primary-600 dark:bg-primary-900/20 dark:text-primary-300;
}
</style>
