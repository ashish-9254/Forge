import { useEffect, useState } from 'react'
import { api, forget, refresh } from './api.js'
import Auth from './Auth.jsx'
import Board from './Board.jsx'

export default function App() {
  const [me, setMe] = useState(undefined)
  const [projects, setProjects] = useState([])
  const [current, setCurrent] = useState(null)
  const [error, setError] = useState('')

  async function enter() {
    const who = await api('/me')
    const list = (await api('/projects')).projects
    setProjects(list)
    setCurrent(list[0]?.key ?? 'mine')
    setMe(who)
  }

  useEffect(() => {
    refresh().then(ok => ok ? enter() : setMe(null))
      .catch(e => setError(e.message))
  }, [])

  async function signOut() {
    try {
      await api('/auth/logout', 'POST')
      forget()
      setMe(null)
    } catch (e) {
      setError(e.message)
    }
  }

  if (error) return <p className="auth error">{error}</p>
  if (me === undefined) return <p className="auth">Loading</p>
  if (!me) return <Auth onDone={enter} />

  const project = projects.find(p => p.key === current)
  const item = (id, label) => (
    <button key={id} className={current === id ? 'nav active' : 'nav'}
      onClick={() => setCurrent(id)}>{label}</button>
  )

  return (
    <div className="shell">
      <nav>
        <strong>IMG Forge</strong>
        {item('mine', 'My Tasks')}
        <div className="meta">Projects</div>
        {projects.map(p => item(p.key, `${p.name} (${p.key})`))}
        <footer>
          {me.member?.summary?.displayName}
          <button className="link" onClick={signOut}>Sign out</button>
        </footer>
      </nav>
      <Board key={current}
        query={current === 'mine' ? 'mine=true' : `project=${current}`}
        heading={project ? project.name : 'My Tasks'} />
    </div>
  )
}
