import { useEffect, useRef, useState } from 'react'
import { accessToken, api, refresh } from './api.js'

const GROUPS = [['PROJECT', 'Project rooms'], ['TASK', 'Task threads'], ['DM', 'Direct messages']]

export default function Chat({ me, onOpen }) {
  const [channels, setChannels] = useState([])
  const [id, setId] = useState(null)
  const [messages, setMessages] = useState([])
  const [people, setPeople] = useState([])
  const [online, setOnline] = useState({})
  const [found, setFound] = useState([])
  const [mentions, setMentions] = useState([])
  const [editing, setEditing] = useState(null)
  const [text, setText] = useState('')
  const [typing, setTyping] = useState('')
  const [live, setLive] = useState(false)
  const [error, setError] = useState('')
  const socket = useRef(null)
  const active = useRef(null)
  const typed = useRef(0)
  active.current = id
  const channel = channels.find(c => c.id === id)
  const label = c => c.dmPeer?.displayName ?? c.name
  const fail = e => setError(e.message)

  const send = frame => {
    if (socket.current?.readyState === WebSocket.OPEN) socket.current.send(JSON.stringify(frame))
  }
  const loadChannels = () => api('/channels').then(d => setChannels(d.channels ?? []))

  async function loadMessages(channelId) {
    const list = (await api(`/channels/${channelId}/messages?limit=50`)).messages ?? []
    if (active.current !== channelId) return
    setMessages(list)
    if (list.length) {
      await api(`/channels/${channelId}/read`, 'POST', { seq: Number(list.at(-1).seq) })
      await loadChannels()
    }
  }

  async function loadPeople(c) {
    const list = c.dmPeer ? [c.dmPeer]
      : (await api(`/projects/${c.projectId}`)).members.map(m => m.member)
    const unique = [...new Map(list.map(p => [p.id, p])).values()]
    setPeople(unique)
    const query = unique.map(p => `memberId=${p.id}`).join('&')
    const reply = await api(`/presence?${query}`)
    setOnline(Object.fromEntries(reply.presence.map(p => [p.memberId, p.status])))
  }

  useEffect(() => { loadChannels().catch(fail) }, [])

  useEffect(() => {
    setMessages([]); setPeople([]); setMentions([]); setEditing(null); setText(''); setTyping('')
    if (id) loadMessages(id).catch(fail)
  }, [id])

  useEffect(() => { if (channel) loadPeople(channel).catch(fail) }, [id, Boolean(channel)])

  useEffect(() => {
    let stopped = false, retry, quiet
    const login = async () => {
      if (await refresh()) send({ authenticate: { accessToken: accessToken() } })
    }
    function connect() {
      const ws = new WebSocket(`${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}/ws`)
      socket.current = ws
      ws.onopen = () => login().catch(fail)
      ws.onclose = () => { setLive(false); if (!stopped) retry = setTimeout(connect, 2000) }
      ws.onmessage = event => {
        const f = JSON.parse(event.data)
        if (f.ready) setLive(true)
        const message = f.messageCreated ?? f.messageEdited
        if (active.current && (f.ready || f.ack || f.messageDeleted || message?.channelId === active.current)) {
          loadMessages(active.current).catch(fail)
        }
        if (f.ready || f.unread || f.channelUpdated) loadChannels().catch(fail)
        if (f.presence) {
          const p = f.presence.presence
          setOnline(old => ({ ...old, [p.memberId]: p.status }))
        }
        if (f.typing && f.typing.channelId === active.current) {
          clearTimeout(quiet)
          setTyping(f.typing.typing ? f.typing.member?.displayName : '')
          quiet = setTimeout(() => setTyping(''), 5000)
        }
        if (f.error) setError(f.error.message)
      }
    }
    connect()
    const ping = setInterval(() => send({ ping: {} }), 25000)
    const renew = setInterval(() => login().catch(fail), 600000)
    return () => {
      stopped = true
      clearTimeout(retry); clearTimeout(quiet); clearInterval(ping); clearInterval(renew)
      socket.current.close()
    }
  }, [])

  function submit(e) {
    e.preventDefault()
    setError('')
    const mentionedMemberIds = mentions.filter(p => text.includes(`@${p.displayName}`)).map(p => p.id)
    if (editing) send({ editMessage: { messageId: editing, bodyMd: text, mentionedMemberIds } })
    else send({ sendMessage: { channelId: id, clientMsgId: crypto.randomUUID(), bodyMd: text, mentionedMemberIds } })
    setText(''); setEditing(null); setMentions([])
  }

  function type(value) {
    setText(value)
    if (Date.now() - typed.current > 3000) {
      typed.current = Date.now()
      send({ setTyping: { channelId: id, typing: true } })
    }
  }

  function mention(memberId) {
    const person = people.find(p => p.id === memberId)
    setMentions([...mentions, person])
    setText(`${text}@${person.displayName} `)
  }

  const search = query => api(query ? `/members?query=${encodeURIComponent(query)}` : '/members?limit=1')
    .then(d => setFound(query ? d.members : [])).catch(fail)

  async function openDm(memberId) {
    try {
      const dm = await api('/dms', 'POST', { memberId })
      await loadChannels(); setId(dm.id); setFound([])
    } catch (e) { fail(e) }
  }

  return (
    <div className="chat">
      <aside>
        {GROUPS.map(([kind, heading]) => (
          <div key={kind}>
            <div className="meta">{heading}</div>
            {channels.filter(c => c.kind === `CHANNEL_KIND_${kind}`).map(c => (
              <button key={c.id} className={c.id === id ? 'nav active' : 'nav'} onClick={() => setId(c.id)}>
                {label(c)}
                {Number(c.unreadCount) > 0 && <span className="badge medium">{c.unreadCount}</span>}
              </button>
            ))}
          </div>
        ))}
        <input placeholder="Message someone" aria-label="Find a member" onChange={e => search(e.target.value)} />
        {found.filter(p => p.id !== me.id).map(p => (
          <button key={p.id} className="nav" onClick={() => openDm(p.id)}>{p.displayName}</button>
        ))}
      </aside>
      <main>
        {!live && <p className="meta">Connecting to chat</p>}
        {error && <p className="error" role="alert">{error}</p>}
        {!channel ? <p>Pick a conversation.</p> : (
          <>
            <h1>{label(channel)}</h1>
            {channel.taskKey && <button className="link start" onClick={() => onOpen(channel.taskKey)}>Open task</button>}
            <div className="meta">
              {people.map(p => `${p.displayName} (${online[p.id] === 'PRESENCE_STATUS_ONLINE' ? 'online' : 'offline'})`).join(', ')}
            </div>
            <div className="messages">
              {messages.map(m => m.kind === 'MESSAGE_KIND_SYSTEM' ? <p key={m.id} className="meta">{m.bodyMd}</p> : (
                <div key={m.id}>
                  <strong>{m.author?.displayName}</strong>{' '}
                  <span className="meta">{new Date(m.createdAt).toLocaleString('en-GB')}</span>
                  <p className="text">{m.deleted ? 'Message deleted' : m.bodyMd}</p>
                  {m.taskLinks?.filter(l => l.taskId).map(l => (
                    <button key={l.key} className="link" onClick={() => onOpen(l.key)}>{l.key}</button>
                  ))}
                  {m.author?.id === me.id && !m.deleted && (
                    <>
                      <button className="link" onClick={() => { setEditing(m.id); setText(m.bodyMd) }}>Edit</button>
                      <button className="link" onClick={() => send({ deleteMessage: { messageId: m.id } })}>Delete</button>
                    </>
                  )}
                </div>
              ))}
            </div>
            <p className="meta">{typing && `${typing} is typing`}</p>
            <form className="composer" onSubmit={submit}>
              <select value="" aria-label="Mention" onChange={e => mention(e.target.value)}>
                <option value="" disabled>@</option>
                {people.map(p => <option key={p.id} value={p.id}>{p.displayName}</option>)}
              </select>
              <input required maxLength="4000" aria-label="Message" placeholder="Write a message"
                value={text} onChange={e => type(e.target.value)} />
              <button className="primary" disabled={!live || channel.archived}>{editing ? 'Save' : 'Send'}</button>
            </form>
          </>
        )}
      </main>
    </div>
  )
}
