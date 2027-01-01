import { useEffect, useState } from 'react'
import { api } from './api.js'

function useData(path) {
  const [data, setData] = useState(null)
  const [error, setError] = useState('')
  const load = () => api(path).then(setData).catch(e => setError(e.message))
  useEffect(() => { setData(null); setError(''); load() }, [path])
  async function change(...args) {
    setError('')
    try { const reply = await api(...args); await load(); return reply }
    catch (e) { setError(e.message) }
  }
  return [data, error, change]
}
const alert = error => error && <p className="error" role="alert">{error}</p>

export function Members({ project }) {
  const [data, error, change] = useData(`/projects/${project}`)
  const [found, setFound] = useState([])
  const [role, setRole] = useState('DEVELOPER')

  async function search(query) {
    setFound(query ? (await api(`/members?query=${encodeURIComponent(query)}`).catch(() => ({}))).members ?? [] : [])
  }

  return (
    <main className="scroll">
      <h1>{project} members</h1>
      {alert(error)}
      {data?.members.map(m => (
        <div className="line" key={m.member.id + m.role}>
          {m.member.displayName} <span className="badge">{m.role.replace('PROJECT_ROLE_', '')}</span>
          {m.flagReason && <span className="badge high">{m.flagReason}</span>}
          <button className="link" onClick={() =>
            change(`/projects/${project}/members/${m.member.id}?role=${m.role}`, 'DELETE')}>Remove</button>
        </div>
      ))}
      <h2>Add a member</h2>
      <div className="bar">
        <input placeholder="Search by name" aria-label="Search members" onChange={e => search(e.target.value)} />
        <select aria-label="Role" value={role} onChange={e => setRole(e.target.value)}>
          <option value="DEVELOPER">Developer</option><option value="MENTOR">Mentor</option>
        </select>
      </div>
      {found.map(m => (
        <div className="line" key={m.id}>{m.displayName}
          <button onClick={() => change(`/projects/${project}/members`, 'POST',
            { memberId: m.id, role: `PROJECT_ROLE_${role}` })}>Add</button>
        </div>
      ))}
    </main>
  )
}

export function Milestones({ project }) {
  const [data, error, change] = useData(`/projects/${project}`)

  async function add(e) {
    e.preventDefault()
    const form = e.target
    const [year, month, day] = form.date.value.split('-').map(Number)
    const ok = await change(`/projects/${project}/milestones`, 'POST',
      { name: form.title.value, dueDate: { year, month, day } })
    if (ok) form.reset()
  }

  return (
    <main className="scroll">
      <h1>{project} milestones</h1>
      {alert(error)}
      {data?.milestones.map(m => (
        <div className="line" key={m.id}>
          <strong>{m.name}</strong>
          {m.dueDate && <span className="meta">due {m.dueDate.day}/{m.dueDate.month}/{m.dueDate.year}</span>}
          <span className="badge">{m.doneTasks} of {m.totalTasks} done</span>
        </div>
      ))}
      <form className="bar" onSubmit={add}>
        <input name="title" required placeholder="Milestone name" />
        <input name="date" type="date" required aria-label="Due date" />
        <button className="primary">Add</button>
      </form>
    </main>
  )
}

export function Search({ query, onOpen }) {
  const [data, error] = useData(`/search?query=${encodeURIComponent(query)}&limit=30`)
  return (
    <main className="scroll">
      <h1>Results for “{query}”</h1>
      {alert(error)}
      {data?.tasks.length === 0 && <p>No tasks match. Try a task key or a word from the title.</p>}
      {data?.tasks.map(t => (
        <button key={t.id} className="nav line" onClick={() => onOpen(t.key)}>
          <span className="key">{t.key}</span> {t.title}
        </button>
      ))}
    </main>
  )
}

export function Tokens() {
  const [data, error, change] = useData('/tokens')
  const [token, setToken] = useState('')

  async function create(e) {
    e.preventDefault()
    const reply = await change('/tokens', 'POST', {
      name: e.target.title.value, scopes: ['tasks:read', 'tasks:write'], expiresInDays: 30,
    })
    if (reply) setToken(reply.token)
  }

  return (
    <main className="scroll">
      <h1>MCP tokens</h1>
      {alert(error)}
      <form className="bar" onSubmit={create}>
        <input name="title" required placeholder="Token name" />
        <button className="primary">Create for 30 days</button>
      </form>
      {token && (
        <>
          <p>Copy this now. It is shown only once.</p>
          <pre className="panel">{`claude mcp add --transport http forge http://localhost:8082/mcp \\
  --header "Authorization: Bearer ${token}"`}</pre>
        </>
      )}
      {data?.tokens?.map(t => (
        <div className="line" key={t.id}>{t.name}
          {t.revokedAt ? <span className="badge">Revoked</span>
            : <button className="link" onClick={() => change(`/tokens/${t.id}`, 'DELETE')}>Revoke</button>}
        </div>
      ))}
    </main>
  )
}
