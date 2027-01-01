import { useCallback, useEffect, useState } from 'react'
import { api } from './api.js'

const COLUMNS = [['BACKLOG', 'Backlog'], ['TODO', 'Todo'], ['IN_PROGRESS', 'In Progress'],
  ['IN_REVIEW', 'In Review'], ['BLOCKED', 'Blocked'], ['DONE', 'Done']]
const PRIORITIES = ['URGENT', 'HIGH', 'MEDIUM', 'LOW']
const TYPES = ['FEATURE', 'BUG', 'CHORE', 'DOCS']
const title = v => v[0] + v.slice(1).toLowerCase().replace('_', ' ')
const EMPTY = { title: '', type: 'FEATURE', priority: 'MEDIUM', description: '', acceptanceCriteria: '' }

export default function Board({ query, heading, project, onOpen }) {
  const [tasks, setTasks] = useState(null)
  const [error, setError] = useState('')
  const [list, setList] = useState(false)
  const [priority, setPriority] = useState('')
  const [who, setWho] = useState('')
  const [form, setForm] = useState(null)
  const [label, setLabel] = useState("")
  const [due, setDue] = useState(new Date().toLocaleDateString("en-CA"))
  const [byDue, setByDue] = useState(false)

  const load = useCallback(
    () => api(`/tasks?${query}&pageSize=100`).then(d => setTasks(d.tasks)), [query])
  const fail = e => setError(e.message)
  useEffect(() => { load().catch(fail) }, [load])

  async function change(work) {
    setError('')
    try { await work(); await load(); return true } catch (e) { fail(e); return false }
  }

  function drop(e, state) {
    e.preventDefault()
    const key = e.dataTransfer.getData('text/plain')
    if (tasks.find(t => t.key === key)?.state === `TASK_STATE_${state}`) return
    change(() => state === 'IN_REVIEW' ? api(`/tasks/${key}/submit-review`, 'POST')
      : state === 'DONE' ? api(`/tasks/${key}/approve`, 'POST')
      : api(`/tasks/${key}`, 'PATCH', { state: `TASK_STATE_${state}` }))
  }

  async function create(e) {
    e.preventDefault()
    const ok = await change(() => api('/tasks', 'POST', {
      ...form, project, type: `TASK_TYPE_${form.type}`, priority: `PRIORITY_${form.priority}`,
    }))
    if (ok) setForm(null)
  }

  const bind = name => ({ value: form[name], onChange: e => setForm({ ...form, [name]: e.target.value }) })
  const people = [...new Set((tasks ?? []).map(t => t.assignee?.displayName).filter(Boolean))]
  const shown = (tasks ?? []).filter(t => (!priority || t.priority === `PRIORITY_${priority}`) &&
    (!who || t.assignee?.displayName === who) && (!label || t.labels.some(l => l.name === label)) && (!byDue || !due || (t.dueDate && new Date(t.dueDate.year, t.dueDate.month - 1, t.dueDate.day) <= new Date(due + "T23:59"))))
  const options = values => values.map(v => <option key={v} value={v}>{title(v)}</option>)

  const card = t => (
    <article key={t.id} className="card" draggable
      onDragStart={e => e.dataTransfer.setData('text/plain', t.key)}>
      <span className="key">{t.key}</span>{' '}
      <span className="badge">{title(t.priority.replace('PRIORITY_', ''))}</span>
      <h3><button className="link" onClick={() => onOpen(t.key)}>{t.title}</button></h3>
      {t.hasOpenBlockers && <span className="badge high">Blocked by another task</span>}
      <div className="meta">{t.assignee?.displayName ?? 'Unassigned'}
        {t.labels.map(l => <span key={l.id} className="badge">{l.name}</span>)}</div>
    </article>
  )

  return (
    <main>
      <h1>{heading}</h1>
      <div className="bar">
        <select aria-label="Priority" value={priority} onChange={e => setPriority(e.target.value)}>
          <option value="">Any priority</option>{options(PRIORITIES)}
        </select>
        <select aria-label="Assignee" value={who} onChange={e => setWho(e.target.value)}>
          <option value="">Anyone</option>{people.map(p => <option key={p}>{p}</option>)}
        </select>
        <select aria-label="Label" value={label} onChange={e => setLabel(e.target.value)}><option value="">Any label</option>{[...new Set((tasks ?? []).flatMap(t => t.labels.map(l => l.name)))].map(n => <option key={n}>{n}</option>)}</select>
        <label><input type="checkbox" checked={byDue} onChange={e => setByDue(e.target.checked)} /> Due by</label>
        <input type="date" aria-label="Due on or before" value={due} onChange={e => setDue(e.target.value)} />
        <button onClick={() => setList(!list)}>{list ? 'Board view' : 'List view'}</button>
        {project && <button className="primary" onClick={() => setForm(EMPTY)}>New task</button>}
      </div>
      {error && <p className="error" role="alert">{error}</p>}
      {form && (
        <form className="panel" onSubmit={create}>
          <input required placeholder="Title" {...bind('title')} />
          <div className="bar">
            <select aria-label="Type" {...bind('type')}>{options(TYPES)}</select>
            <select aria-label="New priority" {...bind('priority')}>{options(PRIORITIES)}</select>
          </div>
          <textarea placeholder="Description" {...bind('description')} />
          <textarea placeholder="Acceptance criteria" {...bind('acceptanceCriteria')} />
          <div className="bar">
            <button className="primary">Create</button>
            <button type="button" onClick={() => setForm(null)}>Cancel</button>
          </div>
        </form>
      )}
      {!tasks ? <p>Loading tasks</p> : list ? (
        <div className="scroll">{shown.map(t => (
          <button key={t.id} className="nav line" onClick={() => onOpen(t.key)}>
            <span className="key">{t.key}</span> {t.title}
            <span className="badge">{title(t.state.replace('TASK_STATE_', ''))}</span>
          </button>
        ))}</div>
      ) : (
        <div className="board">
          {COLUMNS.map(([state, name]) => {
            const here = shown.filter(t => t.state === `TASK_STATE_${state}`)
            return (
              <section key={state} aria-label={name}
                onDragOver={e => e.preventDefault()} onDrop={e => drop(e, state)}>
                <h2>{name}<span>{here.length}</span></h2>
                {here.map(card)}
              </section>
            )
          })}
        </div>
      )}
    </main>
  )
}
