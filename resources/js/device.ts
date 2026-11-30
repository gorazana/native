export type DeviceCapabilities = {
  open_external: boolean
  file_dialog: boolean
  notification: boolean
  tray: boolean
  menu: boolean
}

const unavailable = (): DeviceCapabilities => ({
  open_external: false, file_dialog: false, notification: false, tray: false, menu: false,
})

export type DeviceTransport = { call(method: string, ...args: unknown[]): Promise<unknown> }
const service = 'github.com/gorazana/native.DeviceService'

/** Missing transport/capability means hidden actions, including ordinary web pages. */
export function deviceActions(transport?: DeviceTransport) {
  const capabilities = async (): Promise<DeviceCapabilities> => {
    if (!transport) return unavailable()
    try {
      const value = await transport.call(`${service}.Capabilities`)
      const flags = value as Partial<DeviceCapabilities> | null
      return { ...unavailable(), open_external: flags?.open_external === true }
    } catch { return unavailable() }
  }
  return {
    capabilities,
    async openExternal(url: string): Promise<void> {
      const flags = await capabilities()
      if (!transport || !flags.open_external) throw new Error('Open externally is unavailable on this target')
      await transport.call(`${service}.OpenExternal`, url)
    },
  }
}

/** Load the pinned SDK only in a native WebView; Vite owns its lazy asset URL. */
export async function nativeDevice() {
  if (typeof window === 'undefined' || !('_wails' in window)) return deviceActions()
  try {
    const runtime = await import('../assets/wails-v3.0.0/runtime.js')
    return deviceActions({ call: (method, ...args) => runtime.Call.ByName(method, ...args) })
  } catch { return deviceActions() }
}
