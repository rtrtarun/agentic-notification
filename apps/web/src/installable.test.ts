import { describe, expect, it } from 'vitest'
import manifestText from '../public/manifest.webmanifest?raw'
import html from '../index.html?raw'

// The console can be added to a phone's home screen and opens as an app (no app store, and no
// sign-in for the demo). These checks keep the manifest valid and its icons present.
const manifest = JSON.parse(manifestText) as {
  name: string
  display: string
  start_url: string
  scope: string
  icons: { src: string; sizes: string; purpose: string }[]
}
const publicFiles = Object.keys(import.meta.glob('../public/*.png', { eager: true, query: '?url', import: 'default' })).map(
  (path) => path.replace('../public/', ''),
)

describe('the web app manifest', () => {
  it('opens as a standalone app', () => {
    expect(manifest.name).toBe('Attention')
    expect(manifest.display).toBe('standalone')
  })

  it('uses relative paths, so it works under any base path', () => {
    expect(manifest.start_url.startsWith('/')).toBe(false)
    expect(manifest.scope.startsWith('/')).toBe(false)
    for (const icon of manifest.icons) expect(icon.src.startsWith('/')).toBe(false)
  })

  it('has a 192 and a 512 icon, a maskable icon, and each file exists', () => {
    const sizes = manifest.icons.map((i) => i.sizes)
    expect(sizes).toContain('192x192')
    expect(sizes).toContain('512x512')
    expect(manifest.icons.some((i) => i.purpose === 'maskable')).toBe(true)
    for (const icon of manifest.icons) expect(publicFiles).toContain(icon.src)
  })

  it('is linked from index.html with an icon for iPhone', () => {
    expect(html).toContain('rel="manifest"')
    expect(html).toContain('rel="apple-touch-icon"')
    expect(publicFiles).toContain('apple-touch-icon.png')
  })
})
