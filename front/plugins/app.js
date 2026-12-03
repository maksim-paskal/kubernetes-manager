import Vue from 'vue'

import {
  BNavbar,
  BNavbarNav,
  BFormInput,
  BTable,
  BButton,
  BSpinner,
  ModalPlugin,
  BCard,
  BCardText,
  BCardGroup,
  BTabs,
  BTab,
  BForm,
  BFormTextarea,
  BContainer,
  BRow,
  BCol,
  BInputGroup,
  TooltipPlugin,
  BFormSelect,
  BDropdown,
  BDropdownItem,
  BDropdownDivider,
  BDropdownForm,
  FormCheckboxPlugin,
  BLink
} from 'bootstrap-vue'

import CopyAlert from '~/components/CopyAlert.vue'
import { sessionExpiredMessage } from '~/utils/sessionExpired'
import { rememberRequest, requestDetails } from '~/utils/requestDetails'

Vue.component('b-navbar', BNavbar)
Vue.component('b-navbar-nav', BNavbarNav)
Vue.component('b-alert', CopyAlert)
Vue.component('b-form-input', BFormInput)
Vue.component('b-table', BTable)
Vue.component('b-button', BButton)
Vue.component('b-spinner', BSpinner)
Vue.component('b-card', BCard)
Vue.component('b-card-text', BCardText)
Vue.component('b-card-group', BCardGroup)
Vue.component('b-tabs', BTabs)
Vue.component('b-tab', BTab)
Vue.component('b-form-textarea', BFormTextarea)
Vue.component('b-container', BContainer)
Vue.component('b-row', BRow)
Vue.component('b-col', BCol)
Vue.component('b-input-group', BInputGroup)
Vue.component('b-form', BForm)
Vue.component('b-form-select', BFormSelect)
Vue.component('b-dropdown', BDropdown)
Vue.component('b-dropdown-item', BDropdownItem)
Vue.component('b-dropdown-divider', BDropdownDivider)
Vue.component('b-dropdown-form', BDropdownForm)
Vue.component('b-link', BLink)

Vue.use(ModalPlugin)
Vue.use(TooltipPlugin)
Vue.use(FormCheckboxPlugin)

const KubernetesManager = "kubernetes-manager"

// sessionExpiredAsked is set when the user was asked to reload the page,
// several requests fail together, so the question is shown once per page load
let sessionExpiredAsked = false

// askToReload asks the user to reload the page, the reload goes through oauth2-proxy,
// which asks the user to log in again. The page is not reloaded without the answer,
// the reload drops the input of the user.
async function askToReload() {
  if (sessionExpiredAsked) {
    return
  }

  sessionExpiredAsked = true

  const message = "Your session has expired. Reload the page to log in again?"

  let reload = false
  if (window.$nuxt && window.$nuxt.$bvModal) {
    reload = await window.$nuxt.$bvModal.msgBoxConfirm(message, {
      title: "Session expired",
      okTitle: "Reload",
      cancelTitle: "Not now",
    })
  } else {
    reload = window.confirm(message)
  }

  if (reload) {
    window.location.reload()
  }
}

// installSessionExpiryHandler asks the user to reload the page when a same-origin request is answered with
// a redirect or with 401.
// oauth2-proxy answers an expired session with 302 to /oauth2/start, and the browser cannot follow
// the redirect to the identity provider (cross-origin, no CORS), so fetch fails with "Failed to fetch".
// redirect: "manual" makes the browser return the redirect instead, as an opaqueredirect response.
function installSessionExpiryHandler() {
  if (typeof window === "undefined" || typeof window.fetch !== "function") {
    return
  }

  const originalFetch = window.fetch.bind(window)

  window.fetch = async (input, init = {}) => {
    const url = new URL(typeof Request !== "undefined" && input instanceof Request ? input.url : String(input), window.location.href)
    if (url.origin !== window.location.origin) {
      return originalFetch(input, init)
    }

    // only the api answers an expired session with a redirect or 401, other same-origin requests
    // (report files, for example) keep the browser behaviour
    const apiRequest = url.pathname.startsWith("/api/")
    const response = await originalFetch(input, apiRequest ? { redirect: "manual", ...init } : init)

    const isRequest = typeof Request !== "undefined" && input instanceof Request
    // the error of the response shows the request, see responseError
    rememberRequest(response, (init.method || (isRequest ? input.method : "GET")).toUpperCase(), url, init.body)

    if (!apiRequest || (response.type !== "opaqueredirect" && response.status !== 401)) {
      return response
    }

    // do not wait for the answer, the failed request must show the error at once
    askToReload().catch(() => {})

    throw new Error(sessionExpiredMessage)
  }
}

installSessionExpiryHandler()

Vue.mixin({
  data() {
    return {
      callIsLoading: "",
      errorText: "",
      infoText: "",
    }
  },
  computed: {
    config() {
      return this.$store.state.config
    },
    environment() {
      return this.$store.state.environment;
    },
    user() {
      return this.$store.state.user
    },
  },
  methods: {
    pageTitle(name, namespaced = false) {
      let devider = "::"
      if (namespaced && this.environment && this.environment.Namespace) {
        let name = this.environment.Namespace
        if (this.environment.NamespaceAnnotations && this.environment.NamespaceAnnotations[this.const().LabelEnvironmentName]) {
          name = this.environment.NamespaceAnnotations[this.const().LabelEnvironmentName]
        }
        devider += ` ${name} ::`
      }
      return `Kubernetes Manager ${devider} ${name}`
    },
    const() {
      return {
        LabelEnvironmentName: `${KubernetesManager}/environment-name`,
        LabelRequiredPods: `${KubernetesManager}/requiredRunningPodsCount`,
        LabelLikedPrefix: `${KubernetesManager}/user-liked-`,
        AnnotationAlert: `${KubernetesManager}/alert`,
      }
    },
    namespaceAnnotation(name) {
      if (this.environment.NamespaceAnnotations && this.environment.NamespaceAnnotations[name]) {
        return this.environment.NamespaceAnnotations[name]
      }

      return ""
    },
    namespaceLabel(name) {
      if (this.environment.NamespaceLabels && this.environment.NamespaceLabels[name]) {
        return this.environment.NamespaceLabels[name]
      }

      return ""
    },
    // responseError makes an error from a failed fetch response,
    // the message is the text, an empty line, "x-request-id: <id>" (only if the header exists),
    // "request: <method> <path>", "query: <query>" and "body: <body>" (only if they exist, see
    // utils/requestDetails.js) and "date: <time>" on the last line, the time of the error is in UTC,
    // so the user can send it to support and the request can be found in the logs
    async responseError(response) {
      const time = new Date().toISOString().replace(/\.\d+Z$/, "")
      const text = (await response.text()).trim()
      const requestID = response.headers.get("x-request-id")

      const details = [...requestDetails(response), `date: ${time}`]
      if (requestID) details.unshift(`x-request-id: ${requestID}`)

      return Error(`${text}\n\n${details.join("\n")}`)
    },
    async loadUser() {
      try {
        const info = await fetch("/api/whoami");
        if (info.ok) {
          const data = await info.json();
          this.$store.commit("setUser", { user: data.Result.Name, email: data.Result.Email });
        } else {
          throw await this.responseError(info);
        }
      } catch (e) {
        this.errorText = e.message
      }
    },
    async loadEnvironment(ID) {
      try {
        const info = await fetch(`/api/${ID}/info`);
        if (info.ok) {
          const data = await info.json();
          this.$store.commit("setEnvironment", data.Result);
        } else {
          throw await this.responseError(info);
        }
      } catch (e) {
        this.errorText = e.message
      }
    },
    async loadConfig() {
      try {
        const config = await fetch("/api/front-config")
        if (config.ok) {
          const data = await config.json()
          this.$store.commit("setConfig", data.Result)
        } else {
          throw await this.responseError(config)
        }
      } catch (e) {
        this.errorText = e.message
      }
    },
    async call(op, data, onTop = true) {
      if (op == "make-delete" || op == "make-delete-service" || op == "make-start-autotest" || op == "make-stop-autotest") {
        const sure = await this.$bvModal.msgBoxConfirm("Are you sure?");
        if (!sure) return;
      }

      return this.callEndpoint(`/api/${this.$route.params.environmentID}/${op}`, data, onTop)
    },
    async callEndpoint(endpoint, data, onTop) {
      this.infoText = null
      this.errorText = null
      this.callIsLoading = true

      try {
        this.infoText = null

        let requestHeaders = {
          "Content-Type": "application/json",
        }

        const result = await fetch(endpoint, {
          method: "POST",
          headers: requestHeaders,
          body: JSON.stringify(data),
        });
        if (result.ok) {
          const resultData = await result.json()
          this.infoText = resultData.Result
        } else {
          throw await this.responseError(result)
        }
      } catch (e) {
        this.errorText = e.message
      } finally {
        this.callIsLoading = false

        if (onTop) {
          window.scrollTo(0, 0)
        }
      }
    },
  }
})