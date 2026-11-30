import { describe, expect, it, vi } from 'vitest'

vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ checkAuth: vi.fn(), isAuthenticated: false, isAdmin: false, isSimpleMode: false }) }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ siteName: 'Sub2API', backendModeEnabled: false, cachedPublicSettings: null }) }))
vi.mock('@/stores/adminSettings', () => ({ useAdminSettingsStore: () => ({ customMenuItems: [] }) }))
vi.mock('@/stores/adminCompliance', () => ({ useAdminComplianceStore: () => ({}) }))
vi.mock('@/composables/useNavigationLoading', () => ({
  useNavigationLoadingState: () => ({ startNavigation: vi.fn(), endNavigation: vi.fn() })
}))
vi.mock('@/composables/useRoutePrefetch', () => ({ useRoutePrefetch: () => ({ triggerPrefetch: vi.fn() }) }))
vi.mock('@/views/auth/LoginView.vue', () => ({ default: { template: '<div>Login</div>' } }))

describe('model service route boundary', () => {
  it('registers the overview and purpose views as administrator-only pages', async () => {
    const { default: router } = await import('@/router')
    const overview = router.resolve('/admin/model-services')
    const vectors = router.resolve('/admin/model-services/embeddings')
    expect(overview.matched).toHaveLength(1)
    expect(vectors.matched).toHaveLength(1)
    expect(overview.meta.requiresAuth).toBe(true)
    expect(overview.meta.requiresAdmin).toBe(true)
    expect(vectors.meta.requiresAdmin).toBe(true)
    expect(vectors.params.kind).toBe('embeddings')
  })
})
