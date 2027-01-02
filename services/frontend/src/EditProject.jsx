import { useEffect, useState } from 'react'
import { api } from './api.js'

const repoName = text => text.trim().replace(/^https:\/\/github\.com\/|\.git$|\/$/g, '')

export default function EditProject({ reload }) {
  const [projects, setProjects] = useState([])
  const [form, setForm] = useState(null)
  const [message, setMessage] = useState('')

  const load = () => api('/projects').then(d => setProjects(d.projects)).catch(e => setMessage(e.message))
  useEffect(() => { load() }, [])

  function pick(key) {
    const p = projects.find(x => x.key === key)
    setMessage('')
    setForm(p && { key, name: p.name, description: p.description, githubRepo: p.githubRepo })
  }

  const bind = name => ({ value: form[name], onChange: e => setForm({ ...form, [name]: e.target.value }) })

  async function save(e) {
    e.preventDefault()
    const before = projects.find(p => p.key === form.key)
    const next = { ...form, githubRepo: repoName(form.githubRepo) }
    const body = {}
    for (const name of ['name', 'description', 'githubRepo']) {
      if (next[name] !== before[name]) body[name] = next[name]
    }
    try {
      await api(`/projects/${form.key}`, 'PATCH', body)
      await load()
      await reload()
      setForm(next)
      setMessage('Saved')
    } catch (err) {
      setMessage(err.message)
    }
  }

  return (
    <>
      <h2>Edit a project</h2>
      <div className="bar">
        <select aria-label="Project to edit" value={form?.key ?? ''} onFocus={load}
          onChange={e => pick(e.target.value)}>
          <option value="" disabled>Choose a project</option>
          {projects.map(p => <option key={p.key} value={p.key}>{p.name} ({p.key})</option>)}
        </select>
      </div>
      {form && (
        <form className="panel" onSubmit={save}>
          <input required aria-label="Name" {...bind('name')} />
          <textarea aria-label="Description" placeholder="Description" {...bind('description')} />
          <input aria-label="GitHub repo" placeholder="owner/repo" {...bind('githubRepo')} />
          <button className="primary">Save changes</button>
        </form>
      )}
      {message && <p role="status">{message}</p>}
    </>
  )
}
