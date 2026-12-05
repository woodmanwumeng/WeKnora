import assert from 'node:assert/strict'
import test from 'node:test'

import {
  embeddedAllowedPath,
  embeddedLandingPath,
  embeddedTenantId,
  initEmbedded,
  parseEmbeddedPath,
  resetEmbeddedForTest,
  selectedTenantHeader,
  tenantStorage,
} from './embedded.ts'

function installLocalStorage(initial: Record<string, string> = {}) {
  const store: Record<string, string> = { ...initial }
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: {
      getItem: (key: string) => (key in store ? store[key] : null),
      setItem: (key: string, value: string) => { store[key] = value },
      removeItem: (key: string) => { delete store[key] },
    },
  })
  return store
}

test('parses embedded entry paths and falls back to the knowledge base page', () => {
  assert.deepEqual(parseEmbeddedPath('/embedded/10001/agents'), { tenantId: '10001', page: 'agents' })
  assert.deepEqual(parseEmbeddedPath('/embedded/7'), { tenantId: '7', page: 'knowledge-bases' })
  assert.deepEqual(parseEmbeddedPath('/embedded/7/chat/abc'), { tenantId: '7', page: 'knowledge-bases' })
  assert.deepEqual(parseEmbeddedPath('/embedded/7/toolbox/mcp/'), { tenantId: '7', page: 'toolbox/mcp' })
  assert.equal(parseEmbeddedPath('/platform/agents'), null)
  assert.equal(parseEmbeddedPath('/embedded/abc/agents'), null)
})

test('two frames keep their own space and never touch the shared selection', () => {
  const shared = installLocalStorage({ weknora_selected_tenant_id: '1' })

  resetEmbeddedForTest()
  const frameA = { name: '' }
  assert.equal(initEmbedded({ pathname: '/weknora/embedded/10001/agents' }, '/weknora/', frameA), '10001')
  assert.equal(embeddedLandingPath(), '/platform/agents')
  assert.equal(selectedTenantHeader(), '10001')
  tenantStorage.setItem('weknora_tenant', '{"id":"10001"}')
  assert.equal(tenantStorage.getItem('weknora_tenant'), '{"id":"10001"}')

  resetEmbeddedForTest()
  const frameB = { name: '' }
  initEmbedded({ pathname: '/weknora/embedded/10002' }, '/weknora/', frameB)
  assert.equal(selectedTenantHeader(), '10002')
  assert.equal(tenantStorage.getItem('weknora_tenant'), null)

  assert.equal(shared.weknora_selected_tenant_id, '1')
  assert.equal(shared.weknora_tenant, undefined)
  assert.equal(frameA.name, 'weknora-embed:10001')
  assert.equal(frameB.name, 'weknora-embed:10002')
})

test('a reloaded frame recovers its space from window.name', () => {
  installLocalStorage({ weknora_selected_tenant_id: '1' })
  resetEmbeddedForTest()
  assert.equal(initEmbedded({ pathname: '/weknora/platform/agents' }, '/weknora/', { name: 'weknora-embed:42' }), '42')
  assert.equal(embeddedTenantId(), '42')

  resetEmbeddedForTest()
  assert.equal(initEmbedded({ pathname: '/weknora/platform/agents' }, '/weknora/', { name: 'weknora-embed:x' }), null)
  assert.equal(selectedTenantHeader(), '1')
})

test('standalone mode writes space state to localStorage', () => {
  const shared = installLocalStorage()
  resetEmbeddedForTest()
  initEmbedded({ pathname: '/weknora/platform/knowledge-bases' }, '/weknora/', { name: '' })
  tenantStorage.setItem('weknora_tenant', 't')
  assert.equal(shared.weknora_tenant, 't')
})

test('only management pages are allowed inside a frame', () => {
  assert.equal(embeddedAllowedPath('/platform/knowledge-bases/kb1'), true)
  assert.equal(embeddedAllowedPath('/platform/agents'), true)
  assert.equal(embeddedAllowedPath('/platform/settings'), true)
  assert.equal(embeddedAllowedPath('/platform/chat/s1'), false)
  assert.equal(embeddedAllowedPath('/platform/creatChat'), false)
  assert.equal(embeddedAllowedPath('/platform/automations'), false)
  assert.equal(embeddedAllowedPath('/platform/organizations'), false)
  assert.equal(embeddedAllowedPath('/login'), false)
})
