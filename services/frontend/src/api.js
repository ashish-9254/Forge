let token = null
let refreshing = null

async function send(path, method, body) {
  const headers = {}
  if (token) headers.Authorization = `Bearer ${token}`
  if (method !== 'GET') headers['Content-Type'] = 'application/json'
  const res = await fetch(`/api${path}`, {
    method, headers, body: method === 'GET' ? undefined : JSON.stringify(body ?? {}),
  })
  const data = res.status === 204 ? {} : await res.json().catch(() => ({}))
  return { res, data }
}

// A refresh token works only once, so concurrent callers share one request.
export function refresh() {
  refreshing ??= send('/auth/refresh', 'POST')
    .then(({ res, data }) => {
      token = res.ok ? data.accessToken : null
      return res.ok
    })
    .finally(() => { refreshing = null })
  return refreshing
}

export async function api(path, method = 'GET', body) {
  let { res, data } = await send(path, method, body)
  if (res.status === 401 && !path.startsWith('/auth/') && await refresh()) {
    ;({ res, data } = await send(path, method, body))
  }
  if (!res.ok) throw new Error(data.error || 'Something went wrong. Try again.')
  if (data.accessToken) token = data.accessToken
  return data
}

export function forget() { token = null }
export const accessToken = () => token
