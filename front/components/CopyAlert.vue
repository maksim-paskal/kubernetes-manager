<template>
  <b-alert-base v-bind="$attrs" v-on="$listeners">
    <span ref="content"><slot /></span>
    <b-button v-if="copyable" class="copy-alert-button" variant="secondary" size="sm" :title="title"
      :aria-label="title" @click="copy()">
      <em :class="iconClass" aria-hidden="true" />&nbsp;{{ label }}
    </b-button>
  </b-alert-base>
</template>
<script>
import { BAlert } from 'bootstrap-vue'

const stateCopied = 'copied'
const stateFailed = 'failed'
const stateTimeout = 3000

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
/* the button is at the end of the message, on its own line */
.copy-alert-button {
  display: block;
  margin-top: 0.5rem;
  white-space: normal;
}
</style>
