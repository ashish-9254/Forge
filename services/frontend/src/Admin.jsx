import { useState } from 'react'
import { api } from './api.js'
import EditProject from './EditProject.jsx'

const ROLES = ['ADMIN', 'MENTOR', 'DEVELOPER']

export default function Admin({ reload }) {
  const [found, setFound] = useState([])
  const [person, setPerson] = useState(null)
  const [roles, setRoles] = useState([])
  const [message, setMessage] = useState('')

  async function run(work, done) {
    setMessage('')
    try { await work(); setMessage(done) } catch (e) { setMessage(e.message) }
  }

  const search = query => run(async () => {
    setFound(query ? (await api(`/members?query=${encodeURIComponent(query)}`)).members : [])
  }, '')

  async function project(e, archive) {
    e.preventDefault()
    const f = e.target.closest('form').elements
    const key = f.key.value.trim().toUpperCase()
    await run(async () => {
      if (archive) await api(`/projects/${key}`, 'PATCH', { status: 'PROJECT_STATUS_ARCHIVED' })
      else await api('/projects', 'POST', { key, name: f.title.value, githubRepo: f.repo.value })
      await reload()
    }, archive ? `${key} archived` : `${key} created`)
  }

  return (
    <main className="scroll">
      <h1>Admin</h1>
      {message && <p role="status">{message}</p>}

      <h2>Members</h2>
      <div className="bar">
        <input placeholder="Search by name" aria-label="Search members" onChange={e => search(e.target.value)} />
      </div>
      {found.map(m => (
        <button key={m.id} className="nav line" onClick={() => { setPerson(m); setRoles([]) }}>{m.displayName}</button>
      ))}
      {person && (
        <div className="panel">
          <strong>{person.displayName}</strong>
          <span className="meta">Saving replaces all of this person’s platform roles.</span>
          {ROLES.map(r => (
            <label key={r}>
              <input type="checkbox" style={{ width: 'auto' }} checked={roles.includes(r)}
                onChange={e => setRoles(e.target.checked ? [...roles, r] : roles.filter(x => x !== r))} /> {r}
            </label>
          ))}
          <button className="primary" onClick={() => run(() => api(`/members/${person.id}/roles`, 'PUT',
            { roles: roles.map(r => `ROLE_${r}`) }), 'Roles saved')}>Save roles</button>
          <button onClick={() => run(() => api(`/members/${person.id}/deactivate`, 'POST'),
            'Member deactivated. This cannot be undone here.')}>Deactivate permanently</button>
        </div>
      )}

      <EditProject reload={reload} />
      <h2>Projects</h2>
      <form className="panel" onSubmit={e => project(e, false)}>
        <input name="key" required placeholder="Key, e.g. CHK" />
        <input name="title" placeholder="Name" />
        <input name="repo" placeholder="GitHub repo, e.g. IMG/chakra" />
        <button className="primary">Create project</button>
        <button type="button" onClick={e => project(e, true)}>Archive the project with this key</button>
        <button type="button" onClick={e => { const k = e.target.closest("form").elements.key.value.trim().toUpperCase(); run(async () => { await api(`/projects/${k}`, "PATCH", { status: "PROJECT_STATUS_ACTIVE" }); await reload() }, k + " restored") }}>Restore the project with this key</button>
      </form>
    </main>
  )
}
