// fontEmbedCSS returns the @font-face rules of the page with the fonts as data urls, for html-to-image.
// The styles of the app are inline (no href), and html-to-image can not resolve the root-relative urls
// of the fonts in them (/_nuxt/...), so the icons (bootstrap-icons) are empty boxes in the screenshot.
// It returns undefined when the fonts can not be embedded, html-to-image then tries itself.

const urlRegexp = /url\(\s*(["']?)(.*?)\1\s*\)(?:\s*format\(\s*(["']?)(.*?)\3\s*\))?/g

function readAsDataURL(blob) {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(reader.result)
    reader.onerror = () => reject(reader.error)
    reader.readAsDataURL(blob)
  })
}

// ruleCSS makes the rule with the first source of the font that can be loaded
async function ruleCSS(rule) {
  const base = rule.parentStyleSheet && rule.parentStyleSheet.href ? rule.parentStyleSheet.href : window.location.href
  const src = rule.style.getPropertyValue('src')

  for (const match of src.matchAll(urlRegexp)) {
    const url = match[2]
    let dataURL = url

    if (!url.startsWith('data:')) {
      const response = await fetch(new URL(url, base))
      if (!response.ok) continue

      dataURL = await readAsDataURL(await response.blob())
    }

    const format = match[4] ? ` format("${match[4]}")` : ''
    const style = rule.style
    const props = ['font-family', 'font-weight', 'font-style', 'font-stretch', 'unicode-range']
      .filter((name) => style.getPropertyValue(name))
      .map((name) => `${name}: ${style.getPropertyValue(name)};`)

    return `@font-face { ${props.join(' ')} src: url("${dataURL}")${format}; }`
  }

  return ''
}

let cached = null

export async function fontEmbedCSS() {
  if (cached) return cached

  const rules = []

  for (const sheet of Array.from(document.styleSheets)) {
    let cssRules

    try {
      cssRules = sheet.cssRules
    } catch (e) {
      // a stylesheet of another origin can not be read
      continue
    }

    for (const rule of Array.from(cssRules)) {
      if (rule.type === CSSRule.FONT_FACE_RULE) rules.push(rule)
    }
  }

  try {
    cached = (await Promise.all(rules.map(ruleCSS))).join('\n')
  } catch (e) {
    return undefined
  }

  return cached
}
