import { useCallback, useEffect, useState } from 'react'
import { api } from './api.js'
import Markdown from "react-markdown"
import { CommentBody } from "./Extras.jsx"
import Editor from './Editor.jsx'

const words = (value = '', prefix = '') => {
  const text = value.replace(prefix, '').replaceAll('_', ' ').toLowerCase()
  return text.charAt(0).toUpperCase() + text.slice(1)
}
const when = time => new Date(time).toLocaleString('en-GB', { dateStyle: 'medium', timeStyle: 'short' })
const external = url => url?.startsWith('https://')

export default function TaskPage({ taskKey, back }) {
  const [data, setData] = useState(null)
  const [tab, setTab] = useState('comments')
  const [error, setError] = useState('')
  const [text, setText] = useState('')
  const [internal, setInternal] = useState(false)
  const [step, setStep] = useState('')

  const load = useCallback(async () => {
    const task = await api(`/tasks/${taskKey}`)
    const [c, t, m] = await Promise.all([
      api(`/tasks/${taskKey}/comments?pageSize=100`),
      api(`/tasks/${taskKey}/timeline?pageSize=100`),
      api(`/projects/${taskKey.split('-')[0]}`),
    ])
    setData({ task, comments: c.comments, events: t.events, members: m.members })
  }, [taskKey])

  useEffect(() => { load().catch(e => setError(e.message)) }, [load])

  async function act(path, method = 'POST', body) {
    setError('')
    try {
      await api(path, method, body)
      await load()
      return true
    } catch (e) {
      setError(e.message)
      return false
    }
  }

  if (!data) return <main><p className={error ? 'error' : ''}>{error || 'Loading task'}</p></main>
  const { task, comments, events, members } = data
  const s = task.summary
  const state = s.state.replace('TASK_STATE_', '')
  const pr = task.pullRequests[0]
  const url = `/tasks/${taskKey}`
  const stale = pr?.latestReview?.stale
  const developers = members.filter(m => m.role === 'PROJECT_ROLE_DEVELOPER' && m.member.active)

  async function comment(e) {
    e.preventDefault()
    const ok = await act(`${url}/comments`, 'POST', {
      bodyMd: text, visibility: internal ? 'VISIBILITY_INTERNAL' : 'VISIBILITY_PUBLIC',
    })
    if (ok) setText('')
  }

  async function addStep(e) {
    e.preventDefault()
    if (await act(`${url}/subtasks`, 'POST', { text: step })) setStep('')
  }

  const row = (label, value) => <><dt>{label}</dt><dd>{value || 'None'}</dd></>

  return (
    <div className="task">
      <main>
        <button className="link start" onClick={back}>Back to board</button>
        <h1>{s.title} <span className="badge medium">{words(state)}</span></h1>
        <Editor task={task} act={act} />
        {error && <p className="error" role="alert">{error}</p>}

        <h2>Description</h2>
        <Markdown>{task.description || "No description yet."}</Markdown>
        <h2>Acceptance criteria</h2>
        <div className="box"><Markdown>{task.acceptanceCriteria || "None yet. Review needs them."}</Markdown></div>

        <h2>Sub-tasks</h2>
        {task.subtasks.map(t => (
          <label key={t.id}>
            <input type="checkbox" checked={t.done}
              onChange={() => act(`/subtasks/${t.id}`, 'PATCH', { done: !t.done })} /> {t.text}
          </label>
        ))}
        <form onSubmit={addStep}>
          <input required placeholder="Add a sub-task" value={step} onChange={e => setStep(e.target.value)} />
        </form>

        <div className="tabs">
          {['comments', 'timeline'].map(name => (
            <button key={name} className={tab === name ? 'nav active' : 'nav'}
              onClick={() => setTab(name)}>{words(name)}</button>
          ))}
        </div>

        {tab === 'comments' ? (
          <>
            {comments.map(c => (
              <article key={c.id} className={`card ${c.visibility === 'VISIBILITY_INTERNAL' ? 'internal' : ''}`}>
                <strong>{c.author?.displayName}</strong> <span className="meta">{when(c.createdAt)}</span>
                {c.visibility === 'VISIBILITY_INTERNAL' && <span className="badge high">Internal</span>}
                <CommentBody c={c} act={act} />
              </article>
            ))}
            <form onSubmit={comment}>
              <textarea required rows="3" placeholder="Write a comment" value={text}
                onChange={e => setText(e.target.value)} />
              <label>
                <input type="checkbox" checked={internal} onChange={e => setInternal(e.target.checked)} />
                {' '}Internal (Mentors and Admins only)
              </label>
              <button className="primary">Comment</button>
            </form>
          </>
        ) : (
          <ol className="timeline">
            {events.map(e => (
              <li key={e.id}>
                <strong>{e.actor?.displayName || 'GitHub'}</strong>: {words(e.type)}
                <span className="meta"> {when(e.createdAt)}</span>
                {(e.data?.note || e.data?.summary) && <p className="text">{e.data.note || e.data.summary}</p>}
                {external(e.linkUrl) && <a href={e.linkUrl} target="_blank" rel="noreferrer">Open</a>}
              </li>
            ))}
          </ol>
        )}
      </main>

      <aside>
        <dl>
          {row('Priority', words(s.priority, 'PRIORITY_'))}
          {row('Type', words(s.type, 'TASK_TYPE_'))}
          {row('Assignee', s.assignee && `${s.assignee.displayName}${task.assigneeOnline ? ' (online)' : ''}`)}
          {row('Reviewer', task.reviewer?.displayName)}
          {row('Estimate', task.estimate ? `${task.estimate} points` : '')}
          {row('Blocks', task.blocks.map(t => t.key).join(', '))}
          {row('Blocked by', task.blockedBy.map(t => t.key).join(', '))}
        </dl>

        {pr && (
          <>
            <h2>Pull request #{pr.number}</h2>
            {external(pr.url) && <a href={pr.url} target="_blank" rel="noreferrer">{pr.branch}</a>}
            {pr.ciRuns.map(r => (
              <div key={r.id}>
                {words(r.workflow, 'CI_WORKFLOW_')}: {r.conclusion || r.status}{r.stale && ' (stale)'}
              </div>
            ))}
            {pr.latestReview && <p className="text">{pr.latestReview.summary}</p>}
          </>
        )}

        <select value="" aria-label="Hand off to"
          onChange={e => act(`${url}/handoff`, 'POST', { toMemberId: e.target.value })}>
          <option value="" disabled>Hand off to</option>
          {developers.map(m => <option key={m.member.id} value={m.member.id}>{m.member.displayName}</option>)}
        </select>
        {state === 'IN_PROGRESS' && <button onClick={() => act(`${url}/submit-review`)}>Submit for review</button>}
        {state === 'IN_REVIEW' && (
          <>
            {stale && <p className="box internal">The review is for an older commit.</p>}
            <button className="primary" onClick={() => act(`${url}/approve`)}>Approve and move to Done</button>
            <button onClick={() => act(url, 'PATCH', { state: 'TASK_STATE_IN_PROGRESS' })}>Send back</button>
            <button onClick={() => act(`${url}/re-review`)}>Request re-review</button>
          </>
        )}
      </aside>
    </div>
  )
}
