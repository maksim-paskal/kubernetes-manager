// requestDetails remembers the request of every response, so an error of a failed request can show
// the endpoint, the query and the body, and the user can send them to a developer

const maxBodySize = 1000
// the values of these fields are not shown in the error
const secretKey = /pass|token|secret|key|auth|cookie/i

const requests = new WeakMap()

// rememberRequest is called for every same-origin response, url is a URL object
export function rememberRequest(response, method, url, body) {
  requests.set(response, { method, url, body })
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

  let text = body

  try {
    text = JSON.stringify(hideSecrets(JSON.parse(body)))
  } catch (e) {
    // not a json, a form or a text
  }

  return text.length > maxBodySize ? `${text.slice(0, maxBodySize)}... (${text.length} bytes)` : text
}

// requestDetails returns the lines "request: POST /path", "query: a=b" and "body: {...}",
// the line is skipped when there is nothing to show
export function requestDetails(response) {
  const request = requests.get(response)
  if (!request) return []

  const lines = [`request: ${request.method} ${request.url.pathname}`]

  const query = request.url.search.replace(/^\?/, '')
  if (query) lines.push(`query: ${query}`)

  const body = bodyText(request.body)
  if (body) lines.push(`body: ${body}`)

  return lines
}
