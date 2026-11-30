<template>
  <div class="space-y-3">
    <label class="input-label">
      {{ t('admin.accounts.media.provider') }}
      <select
        :value="provider"
        class="input mt-1"
        data-testid="media-provider"
        @change="emit('update:provider', ($event.target as HTMLSelectElement).value)"
      >
        <option value="">{{ t('admin.accounts.media.standard') }}</option>
        <option value="cloudflare">Cloudflare Workers AI</option>
        <option value="edge-tts">Edge TTS</option>
        <option value="google-tts">Google TTS</option>
        <option v-if="provider && !MEDIA_PROVIDERS.includes(provider as typeof MEDIA_PROVIDERS[number])" :value="provider">{{ provider }}</option>
      </select>
    </label>
    <template v-if="provider === 'cloudflare'">
      <label class="input-label">
        Cloudflare Account ID
        <input
          :value="accountId"
          type="text"
          required
          maxlength="32"
          pattern="[a-fA-F0-9]{32}"
          class="input mt-1 font-mono"
          data-testid="cloudflare-account-id"
          @input="emit('update:accountId', ($event.target as HTMLInputElement).value)"
        />
      </label>
      <label class="input-label">
        Cloudflare API Token
        <input
          :value="token"
          type="password"
          :required="!canKeepToken"
          autocomplete="new-password"
          class="input mt-1 font-mono"
          data-testid="cloudflare-api-token"
          @input="emit('update:token', ($event.target as HTMLInputElement).value)"
        />
      </label>
      <p v-if="canKeepToken" class="input-hint">{{ t('admin.accounts.leaveEmptyToKeep') }}</p>
      <p class="input-hint">{{ t('admin.accounts.media.cloudflareHint') }}</p>
    </template>
    <p v-else-if="isKeylessMediaProvider(provider)" class="input-hint">{{ t('admin.accounts.media.freeTtsHint') }}</p>
    <p v-if="provider" class="input-hint">{{ t('admin.accounts.media.billingHint') }}</p>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { MEDIA_PROVIDERS, isKeylessMediaProvider } from './credentialsBuilder'

defineProps<{ provider: string; accountId: string; token: string; canKeepToken?: boolean }>()
const emit = defineEmits<{
  'update:provider': [value: string]
  'update:accountId': [value: string]
  'update:token': [value: string]
}>()
const { t } = useI18n()
</script>
