import { afterEach, describe, expect, it, vi } from 'vitest'
import { deviceActions, nativeDevice } from './device'

const { byName } = vi.hoisted(() => ({ byName: vi.fn() }))
vi.mock('../assets/wails-v3.0.0/runtime.js', () => ({ Call: { ByName: byName } }))

afterEach(() => {
  vi.resetAllMocks()
  vi.unstubAllGlobals()
})

describe('optional native device capabilities', () => {
  it('hides every action when the browser has no bridge', async () => {
    const device = await nativeDevice()
    expect(Object.values(await device.capabilities())).toEqual([false, false, false, false, false])
    await expect(device.openExternal('https://example.test')).rejects.toThrow('unavailable')
    expect(byName).not.toHaveBeenCalled()
  })

  it('uses the pinned runtime SDK inside a Wails WebView', async () => {
    vi.stubGlobal('_wails', {})
    byName.mockResolvedValue({ open_external: true })
    const device = await nativeDevice()
    expect((await device.capabilities()).open_external).toBe(true)
    await device.openExternal('https://example.test/help')
    expect(byName).toHaveBeenLastCalledWith('github.com/gorazana/native.DeviceService.OpenExternal', 'https://example.test/help')
  })

  it('hides actions when the native runtime has no registered device service', async () => {
    vi.stubGlobal('_wails', {})
    byName.mockRejectedValue(new Error('service not registered'))
    const device = await nativeDevice()
    expect(Object.values(await device.capabilities())).toEqual([false, false, false, false, false])
    await expect(device.openExternal('https://example.test')).rejects.toThrow('unavailable')
    expect(byName).toHaveBeenCalledWith('github.com/gorazana/native.DeviceService.Capabilities')
  })

  it('fails closed when capability discovery fails', async () => {
    const call = vi.fn().mockRejectedValue(new Error('not registered'))
    expect((await deviceActions({ call }).capabilities()).open_external).toBe(false)
  })

  it('exposes only the implemented capability and calls its named service', async () => {
    const call = vi.fn().mockResolvedValue({ open_external: true, tray: true })
    const device = deviceActions({ call })
    expect(await device.capabilities()).toEqual({ open_external: true, file_dialog: false, notification: false, tray: false, menu: false })
    await device.openExternal('https://example.test/help')
    expect(call).toHaveBeenLastCalledWith('github.com/gorazana/native.DeviceService.OpenExternal', 'https://example.test/help')
  })

  it('hides actions when the runtime asset cannot load', async () => {
    vi.stubGlobal('_wails', {})
    vi.resetModules()
    vi.doMock('../assets/wails-v3.0.0/runtime.js', () => { throw new Error('runtime unavailable') })
    try {
      const reloaded = await import('./device')
      const device = await reloaded.nativeDevice()
      expect(Object.values(await device.capabilities())).toEqual([false, false, false, false, false])
      await expect(device.openExternal('https://example.test')).rejects.toThrow('unavailable')
    } finally {
      vi.doUnmock('../assets/wails-v3.0.0/runtime.js')
    }
  })
})
