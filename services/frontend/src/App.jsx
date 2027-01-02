import { useEffect, useRef, useState } from 'react'
import { api, forget, refresh } from './api.js'
import Admin from './Admin.jsx'
import Auth from './Auth.jsx'
import Board from './Board.jsx'
import Chat from './Chat.jsx'
import TaskPage from './TaskPage.jsx'
import { AddEmail } from './Extras.jsx'
import { Members, Milestones, Search, Tokens } from './Pages.jsx'

const archived = p => p?.status === 'PROJECT_STATUS_ARCHIVED'
// "ACTIVE" sorts before "ARCHIVED", so the first project is an active one.
const loadProjects = async () =>
  (await api('/projects')).projects.sort((a, b) => a.status.localeCompare(b.status))

export default function App() {
  const [me, setMe] = useState(undefined)
  const [projects, setProjects] = useState([])
  const [view, setView] = useState({ page: 'mine' })
  const [open, setOpen] = useState(null)
  const [error, setError] = useState('')
  const [unread, setUnread] = useState(0)
  const box = useRef(null)

  async function enter() {
    const who = await api('/me')
    const found = await loadProjects()
    setProjects(found)
    setView(found[0] && !archived(found[0]) ? { page: 'board', key: found[0].key } : { page: 'mine' })
    setMe(who)
  }

  useEffect(() => {
    refresh().then(ok => ok ? enter() : setMe(null)).catch(e => setError(e.message))
    const keys = e => {
      if ((e.ctrlKey || e.metaKey) && e.key === 'k') { e.preventDefault(); box.current?.focus() }
    }
    window.addEventListener('keydown', keys)
    return () => window.removeEventListener('keydown', keys)
  }, [])

  useEffect(() => {
    if (!me) return
    const get = () => api('/unread').then(d => setUnread(Number(d.total ?? 0))).catch(() => {})
    get()
    const timer = setInterval(get, 15000)
    return () => clearInterval(timer)
  }, [me])

  const go = next => { setOpen(null); setView(next) }
  const reload = () => loadProjects().then(setProjects)

  async function signOut() {
    try { await api('/auth/logout', 'POST'); forget(); setOpen(null); setMe(null) }
    catch (e) { setError(e.message) }
  }

  if (error) return <p className="auth error">{error}</p>
  if (me === undefined) return <p className="auth">Loading</p>
  if (!me) return <Auth onDone={enter} />

  const item = (page, label, key) => (
    <button key={page + key}
      className={!open && view.page === page && view.key === key ? 'nav active' : 'nav'}
      onClick={() => go({ page, key })}>{label}</button>
  )
  const folder = p => (
    <div className="folder" key={p.key}>
      {item('board', `${p.name} (${p.key})`, p.key)}
      {view.key === p.key && (
        <div className="folder sub">
          {item('members', 'Members', p.key)}
          {item('milestones', 'Milestones', p.key)}
        </div>
      )}
    </div>
  )
  const { page, key } = view
  const current = projects.find(p => p.key === key)
  const old = projects.filter(archived)

  return (
    <div className="shell">
      <nav>
        <strong>IMG Forge</strong>
        <form onSubmit={e => { e.preventDefault(); go({ page: 'search', key: box.current.value.trim() }) }}>
          <input ref={box} required aria-label="Search tasks" placeholder="Search (Ctrl K)" />
        </form>
        {item('mine', 'My Tasks')}
        {item('chat', unread ? `Chat (${unread})` : 'Chat')}
        <div className="meta">Projects</div>
        {projects.filter(p => !archived(p)).map(folder)}
        {old.length > 0 && (
          <details>
            <summary className="meta">Archived ({old.length})</summary>
            {old.map(folder)}
          </details>
        )}
        <footer>
          {me.roles.some(r => /admin/i.test(r)) && item('admin', 'Admin')}
          {item('email', 'Add email login')}
          {item('tokens', 'MCP tokens')}
          {me.member?.summary?.displayName}
          <button className="link" onClick={signOut}>Sign out</button>
        </footer>
      </nav>
      {open ? <TaskPage key={open} taskKey={open} back={() => setOpen(null)} />
        : page === 'chat' ? <Chat me={me} onOpen={setOpen} />
        : page === 'members' ? <Members project={key} />
        : page === 'milestones' ? <Milestones project={key} />
        : page === 'search' ? <Search query={key} onOpen={setOpen} />
        : page === 'admin' ? <Admin reload={reload} />
        : page === 'email' ? <AddEmail />
        : page === 'tokens' ? <Tokens />
        : <Board key={key ?? 'mine'} project={archived(current) ? undefined : key} onOpen={setOpen}
            query={key ? `project=${key}` : 'mine=true'}
            heading={current ? current.name + (archived(current) ? ' (archived, read-only)' : '') : 'My Tasks'} />}
    </div>
  )
}
