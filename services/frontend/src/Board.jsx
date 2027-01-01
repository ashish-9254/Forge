import { useCallback, useEffect, useState } from 'react'
import { api } from './api.js'

const COLUMNS = [
  ['BACKLOG', 'Backlog'], ['TODO', 'Todo'], ['IN_PROGRESS', 'In Progress'],
  ['IN_REVIEW', 'In Review'], ['BLOCKED', 'Blocked'], ['DONE', 'Done'],
]
const title = value => value ? value[0] + value.slice(1).toLowerCase() : ''
const initials = name => name.split(' ').map(w => w[0]).join('').slice(0, 2).toUpperCase()

function Card({ task }) {
  const priority = task.priority.replace('PRIORITY_', '')
  const due = task.dueDate &&
    new Date(task.dueDate.year, task.dueDate.month - 1, task.dueDate.day)
      .toLocaleDateString('en-GB', { day: 'numeric', month: 'short' })
  return (
    <article className="card" draggable
      onDragStart={e => e.dataTransfer.setData('text/plain', task.key)}>
      <div className="row">
        <span className="key">{task.key}</span>
        <span className={`badge ${priority.toLowerCase()}`}>{title(priority)}</span>
      </div>
      <h3>{task.title}</h3>
      {task.hasOpenBlockers && <span className="badge high">Blocked by another task</span>}
      <div className="meta">{title(task.type.replace('TASK_TYPE_', ''))}{due && `, due ${due}`}</div>
      <div className="row">
        <span>{task.labels.map(l => <span key={l.id} className="badge">{l.name}</span>)}</span>
        {task.assignee
          ? <span className="avatar" title={task.assignee.displayName}>{initials(task.assignee.displayName)}</span>
          : <span className="meta">Unassigned</span>}
      </div>
    </article>
  )
}

export default function Board({ query, heading }) {
  const [tasks, setTasks] = useState(null)
  const [error, setError] = useState('')

  const load = useCallback(async () => {
    const data = await api(`/tasks?${query}&pageSize=100`)
    setTasks(data.tasks)
  }, [query])

  useEffect(() => { load().catch(e => setError(e.message)) }, [load])

  async function drop(e, state) {
    e.preventDefault()
    const key = e.dataTransfer.getData('text/plain')
    const task = tasks.find(t => t.key === key)
    if (!task || task.state === `TASK_STATE_${state}`) return
    setError('')
    try {
      // Review and approval have their own routes; the server checks permissions.
      if (state === 'IN_REVIEW') await api(`/tasks/${key}/submit-review`, 'POST')
      else if (state === 'DONE') await api(`/tasks/${key}/approve`, 'POST')
      else await api(`/tasks/${key}`, 'PATCH', { state: `TASK_STATE_${state}` })
      await load()
    } catch (err) {
      setError(err.message)
    }
  }

  return (
    <main>
      <h1>{heading}</h1>
      {error && <p className="error" role="alert">{error}</p>}
      {!tasks ? !error && <p>Loading tasks</p> : (
        <div className="board">
          {COLUMNS.map(([state, name]) => {
            const list = tasks.filter(t => t.state === `TASK_STATE_${state}`)
            return (
              <section key={state} aria-label={name}
                onDragOver={e => e.preventDefault()} onDrop={e => drop(e, state)}>
                <h2>{name}<span>{list.length}</span></h2>
                {list.map(t => <Card key={t.id} task={t} />)}
              </section>
            )
          })}
        </div>
      )}
      <p className="meta">Drag a card to change its state. Blocked and Done need a Mentor or Admin.</p>
    </main>
  )
}
