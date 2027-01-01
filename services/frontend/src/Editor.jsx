import { useEffect, useState } from 'react'
import { api } from './api.js'

const pad = n => String(n).padStart(2, '0')
const toForm = task => {
  const s = task.summary
  return {
    title: s.title, description: task.description, acceptanceCriteria: task.acceptanceCriteria,
    priority: s.priority, type: s.type, reviewerId: task.reviewer?.id ?? '',
    milestoneId: s.milestoneId, labels: s.labels.map(l => l.id), estimate: task.estimate,
    due: s.dueDate ? `${s.dueDate.year}-${pad(s.dueDate.month)}-${pad(s.dueDate.day)}` : '',
  }
}

export default function Editor({ task, act }) {
  const [form, setForm] = useState(null)
  const [project, setProject] = useState(null)
  const [label, setLabel] = useState('')
  const [blocker, setBlocker] = useState('')
  const key = task.summary.key
  const projectKey = key.split('-')[0]
  const url = `/tasks/${key}`

  const loadProject = () => api(`/projects/${projectKey}`).then(setProject).catch(() => {})
  useEffect(() => { loadProject() }, [projectKey])

  if (!form) return <button className="start" onClick={() => setForm(toForm(task))}>Edit task</button>

  const set = (name, value) => setForm({ ...form, [name]: value })
  const bind = name => ({ value: form[name], onChange: e => set(name, e.target.value) })

  async function save(e) {
    e.preventDefault()
    // Only changed fields are sent, because some roles may change only some of them.
    const before = toForm(task)
    const body = {}
    for (const name of ['title', 'description', 'acceptanceCriteria', 'priority', 'type', 'reviewerId', 'milestoneId']) {
      if (form[name] !== before[name]) body[name] = form[name]
    }
    if (Number(form.estimate) !== before.estimate) body.estimate = Number(form.estimate)
    if (String(form.labels) !== String(before.labels)) body.labelIds = { ids: form.labels }
    if (form.due && form.due !== before.due) {
      const [year, month, day] = form.due.split('-').map(Number)
      body.dueDate = { year, month, day }
    }
    if (!Object.keys(body).length || await act(url, 'PATCH', body)) setForm(null)
  }

  async function addLabel() {
    if (label && await act(`/projects/${projectKey}/labels`, 'POST', { name: label, color: '#4a5cd6' })) {
      setLabel('')
      await loadProject()
    }
  }

  const options = (prefix, names) => names.map(n =>
    <option key={n} value={prefix + n}>{n.charAt(0) + n.slice(1).toLowerCase()}</option>)

  return (
    <form className="panel" onSubmit={save}>
      <input required aria-label="Title" {...bind('title')} />
      <textarea rows="4" placeholder="Description" {...bind('description')} />
      <textarea rows="4" placeholder="Acceptance criteria" {...bind('acceptanceCriteria')} />
      <select aria-label="Priority" {...bind('priority')}>
        {options('PRIORITY_', ['URGENT', 'HIGH', 'MEDIUM', 'LOW'])}
      </select>
      <select aria-label="Type" {...bind('type')}>
        {options('TASK_TYPE_', ['FEATURE', 'BUG', 'CHORE', 'DOCS'])}
      </select>
      <select aria-label="Reviewer" {...bind('reviewerId')}>
        <option value="">No reviewer</option>
        {project?.members.filter(m => m.role === 'PROJECT_ROLE_MENTOR').map(m =>
          <option key={m.member.id} value={m.member.id}>{m.member.displayName}</option>)}
      </select>
      <select aria-label="Milestone" {...bind('milestoneId')}>
        <option value="">No milestone</option>
        {project?.milestones.map(m => <option key={m.id} value={m.id}>{m.name}</option>)}
      </select>
      <input type="date" aria-label="Due date" {...bind('due')} />
      <input type="number" min="0" aria-label="Estimate" {...bind('estimate')} />
      <div>
        {project?.labels.map(l => (
          <label key={l.id}>
            <input type="checkbox" style={{ width: 'auto' }} checked={form.labels.includes(l.id)}
              onChange={e => set('labels', e.target.checked
                ? [...form.labels, l.id] : form.labels.filter(id => id !== l.id))} /> {l.name}{' '}
          </label>
        ))}
      </div>
      <div className="bar">
        <input placeholder="New label" value={label} onChange={e => setLabel(e.target.value)} />
        <button type="button" onClick={addLabel}>Add label</button>
      </div>
      <div className="bar">
        <input placeholder="Blocked by, e.g. CHK-2" value={blocker} onChange={e => setBlocker(e.target.value)} />
        <button type="button" onClick={async () => {
          if (blocker && await act(`${url}/blockers`, 'POST', { blocker })) setBlocker('')
        }}>Add blocker</button>
        {task.blockedBy.map(t => (
          <button type="button" key={t.key} onClick={() => act(`${url}/blockers/${t.key}`, 'DELETE')}>
            Remove {t.key}
          </button>
        ))}
      </div>
      <div className="bar">
        <button className="primary">Save</button>
        <button type="button" onClick={() => setForm(null)}>Cancel</button>
      </div>
    </form>
  )
}
