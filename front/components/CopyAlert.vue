<template>
  <b-alert-base v-bind="$attrs" v-on="$listeners">
    <span ref="content"><slot /></span>
    <div v-if="copyable" class="copy-alert-buttons">
      <b-button v-if="sessionExpired()" variant="primary" size="sm" title="reload the page to log in again"
        @click="reload()">
        <em class="bi bi-arrow-clockwise" aria-hidden="true" />&nbsp;Reload
      </b-button>
      <b-button variant="secondary" size="sm" :title="title" :aria-label="title" @click="copy()">
        <em :class="iconClass" aria-hidden="true" />&nbsp;{{ label }}
      </b-button>
      <b-button variant="secondary" size="sm" :disabled="screenshotState === 'busy'" :title="screenshotTitle"
        :aria-label="screenshotTitle" @click="screenshot()">
        <em :class="screenshotIconClass" aria-hidden="true" />&nbsp;{{ screenshotLabel }}
      </b-button>
    </div>
  </b-alert-base>
</template>
<script>
import { BAlert } from 'bootstrap-vue'
// the library is in the main bundle (15 KB), a separate chunk can fail to load
// (expired session, a new version of the app, a rate limit), and the screenshot is needed just
// when something is already broken
import { toBlob } from 'html-to-image'
import { sessionExpiredMessage } from '~/utils/sessionExpired'
import { fontEmbedCSS } from '~/utils/fontEmbedCSS'

const stateCopied = 'copied'
const stateFailed = 'failed'
const stateBusy = 'busy'
const stateSaved = 'saved'
const stateTimeout = 3000
const maxCanvasSide = 16384
const maxCanvasArea = 64 * 1024 * 1024

// slotText returns the text of the slot vnodes
function slotText(vnodes) {
  return (vnodes || []).map((vnode) => (vnode.text || '') + slotText(vnode.children)).join('')
}

// CopyAlert is registered as the global b-alert, an error alert
// gets a button that copies the text of the error to the clipboard
export default {
  inheritAttrs: false,
  // v-model of the b-alert is the show property
  model: {
    prop: 'show',
    event: 'input',
  },
  components: {
    'b-alert-base': BAlert,
  },
  data() {
    return {
      state: '',
      stateTimer: null,
      screenshotState: '',
      screenshotTimer: null,
      destroyed: false,
    }
  },
  computed: {
    copyable() {
      return this.$attrs.variant === 'danger'
    },
    title() {
      if (this.state === stateCopied) return 'copied'
      if (this.state === stateFailed) return 'copy failed'

      return 'copy the error'
    },
    label() {
      if (this.state === stateCopied) return 'Copied'
      if (this.state === stateFailed) return 'Copy failed'

      return 'Copy'
    },
    iconClass() {
      if (this.state === stateCopied) return 'bi bi-clipboard-check-fill'
      if (this.state === stateFailed) return 'bi bi-clipboard-x'

      return 'bi bi-clipboard'
    },
    screenshotTitle() {
      if (this.screenshotState === stateBusy) return 'making the screenshot'
      if (this.screenshotState === stateCopied) return 'screenshot copied, paste it with Ctrl+V'
      if (this.screenshotState === stateSaved) return 'screenshot saved to a file, the clipboard is not available'
      if (this.screenshotState === stateFailed) return 'screenshot failed'

      return 'copy the screenshot of the page'
    },
    screenshotLabel() {
      if (this.screenshotState === stateBusy) return 'Screenshot...'
      if (this.screenshotState === stateCopied) return 'Copied'
      if (this.screenshotState === stateSaved) return 'Saved to file'
      if (this.screenshotState === stateFailed) return 'Screenshot failed'

      return 'Screenshot'
    },
    screenshotIconClass() {
      if (this.screenshotState === stateCopied || this.screenshotState === stateSaved) return 'bi bi-check-lg'
      if (this.screenshotState === stateFailed) return 'bi bi-x-lg'

      return 'bi bi-camera'
    },
  },
  beforeDestroy() {
    this.destroyed = true
    clearTimeout(this.stateTimer)
    clearTimeout(this.screenshotTimer)
  },
  methods: {
    // sessionExpired is true when the alert shows the error of the expired session,
    // it is called in the template, so it is checked again when the message changes
    sessionExpired() {
      return slotText(this.$slots.default).includes(sessionExpiredMessage)
    },
    reload() {
      window.location.reload()
    },
    // renderScreenshot makes the png of the current page, the buttons of the alerts are not on it
    async renderScreenshot() {
      // a canvas has a size limit (less in Safari), a long page is made smaller
      const width = Math.max(document.body.scrollWidth, 1)
      const height = Math.max(document.body.scrollHeight, 1)
      const pixelRatio = Math.min(
        window.devicePixelRatio || 1,
        maxCanvasSide / Math.max(width, height),
        Math.sqrt(maxCanvasArea / (width * height)),
      )

      const make = async (options) => {
        const blob = await toBlob(document.body, {
          backgroundColor: '#fff',
          pixelRatio,
          filter: (node) => !(node.classList && node.classList.contains('copy-alert-buttons')),
          ...options,
        })

        if (!blob) throw new Error('the image is empty')

        return blob
      }

      try {
        // without the fonts the icons are empty boxes, see utils/fontEmbedCSS.js
        return await make({ fontEmbedCSS: await fontEmbedCSS() })
      } catch (e) {
        // a screenshot without the icons is better than no screenshot
        console.warn('can not make the screenshot, try without the fonts and with the scale 1', e)

        return make({ skipFonts: true, pixelRatio: Math.min(pixelRatio, 1) })
      }
    },
    // screenshot copies the screenshot of the page to the clipboard, so the user can paste it
    // to a chat or a ticket, when the clipboard has no images (http) the screenshot is saved to a file
    async screenshot() {
      if (this.screenshotState === stateBusy) return

      this.screenshotState = stateBusy
      clearTimeout(this.screenshotTimer)

      // the clipboard is written in the click handler with a promise of the image,
      // browsers (Safari) do not allow to write it after a long wait
      const blobPromise = this.renderScreenshot()
      let result = stateFailed

      try {
        if (navigator.clipboard && navigator.clipboard.write && typeof ClipboardItem !== 'undefined') {
          try {
            await navigator.clipboard.write([new ClipboardItem({ 'image/png': blobPromise })])
            result = stateCopied
          } catch (e) {
            console.warn('can not copy the screenshot to the clipboard', e)
            result = stateFailed
          }
        }

        if (result !== stateCopied) {
          this.saveScreenshot(await blobPromise)
          result = stateSaved
        }
      } catch (e) {
        console.error('can not make the screenshot', e)
        result = stateFailed
      }

      // the alert can be removed while the screenshot is made
      if (this.destroyed) return

      this.screenshotState = result
      this.screenshotTimer = setTimeout(() => {
        this.screenshotState = ''
      }, stateTimeout)
    },
    saveScreenshot(blob) {
      const url = URL.createObjectURL(blob)
      const link = document.createElement('a')
      link.download = `screenshot-${new Date().toISOString().replace(/\.\d+Z$/, '').replace(/:/g, '-')}.png`
      link.href = url
      link.click()

      setTimeout(() => URL.revokeObjectURL(url), 1000)
    },
    async copy() {
      const text = this.$refs.content.textContent.trim()
      let ok = false

      try {
        await navigator.clipboard.writeText(text)
        ok = true
      } catch (e) {
        // navigator.clipboard exists only in a secure context (https or localhost)
        ok = this.copyFallback(text)
      }

      // the alert can be removed while the clipboard is written
      if (this.destroyed) return

      this.state = ok ? stateCopied : stateFailed
      clearTimeout(this.stateTimer)
      this.stateTimer = setTimeout(() => {
        this.state = ''
      }, stateTimeout)
    },
    copyFallback(text) {
      const active = document.activeElement
      const textarea = document.createElement('textarea')
      textarea.value = text
      textarea.style.position = 'fixed'
      textarea.style.opacity = '0'

      try {
        document.body.appendChild(textarea)
        textarea.select()

        return document.execCommand('copy')
      } catch (e) {
        return false
      } finally {
        if (textarea.parentNode) textarea.parentNode.removeChild(textarea)
        // do not leave the focus on the removed textarea
        if (active && active.focus) active.focus({ preventScroll: true })
      }
    },
  },
}
</script>
<style>
/* the buttons are at the end of the message, on their own line */
.copy-alert-buttons {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  margin-top: 0.5rem;
}

/* .alert-danger keeps the line breaks, the label of a button must not */
.copy-alert-buttons .btn {
  white-space: normal;
}
</style>
