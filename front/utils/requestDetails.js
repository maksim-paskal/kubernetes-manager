// requestDetails remembers the request of every response, so an error of a failed request can show
// the endpoint, the query and the body, and the user can send them to a developer

const maxBodySize = 1000
// the values of the fields with these names are not shown in the error
const secretKey = /pass|token|secret|auth|cookie|api[-_]?key|private[-_]?key|access[-_]?key/i
// name=value pairs of a query or of a form body
const formPair = /([^&=?#\s]+)=([^&\s]*)/g

const requests = new WeakMap()

// rememberRequest is called for every same-origin response, url is a URL object
export function rememberRequest(response, method, url, body) {
  requests.set(response, { method, url, body })
}

// redactForm hides the values of the secret fields in a query or a form body
function redactForm(text) {
  return text.replace(formPair, (pair, name) => (secretKey.test(name) ? `${name}=***` : pair))
}

function hideSecrets(value) {
  if (Array.isArray(value)) return value.map(hideSecrets)

  if (value && typeof value === 'object') {
    const result = {}

    for (const [key, item] of Object.entries(value)) {
      result[key] = secretKey.test(key) ? '***' : hideSecrets(item)
    }

    return result
  }

  return value
}

function bodyText(body) {
  if (typeof body !== 'string' || body === '') return ''

  let text = redactForm(body)

  try {
    text = JSON.stringify(hideSecrets(JSON.parse(body)))
  } catch (e) {
    // not a json, the form redaction above is used
  }

  return text.length > maxBodySize ? `${text.slice(0, maxBodySize)}... (${text.length} bytes)` : text
}

// requestDetails returns the lines "request: POST /path", "query: a=b" and "body: {...}",
// the line is skipped when there is nothing to show
export function requestDetails(response) {
  const request = requests.get(response)
  if (!request) return []

  const lines = [`request: ${request.method} ${request.url.pathname}`]

  const query = redactForm(request.url.search.replace(/^\?/, ''))
  if (query) lines.push(`query: ${query}`)

  const body = bodyText(request.body)
  if (body) lines.push(`body: ${body}`)

  return lines
}
