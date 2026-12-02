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
    </div>
  </b-alert-base>
</template>
<script>
import { BAlert } from 'bootstrap-vue'
import { sessionExpiredMessage } from '~/utils/sessionExpired'

const stateCopied = 'copied'
const stateFailed = 'failed'
const stateTimeout = 3000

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
  },
  beforeDestroy() {
    this.destroyed = true
    clearTimeout(this.stateTimer)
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
