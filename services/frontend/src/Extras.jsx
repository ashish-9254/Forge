import { useState } from 'react'
import Markdown from 'react-markdown'
import { api, refresh } from './api.js'

export function CommentBody({ c, act }) {
  const [text, setText] = useState(null)
  if (c.deleted) return <p className="meta">Comment deleted</p>
  if (text !== null) {
    return (
      <form onSubmit={async e => {
        e.preventDefault()
        if (await act(`/comments/${c.id}`, 'PATCH', { bodyMd: text })) setText(null)
      }}>
        <textarea required aria-label="Edit comment" value={text} onChange={e => setText(e.target.value)} />
        <button>Save</button>
        <button type="button" onClick={() => setText(null)}>Cancel</button>
      </form>
    )
  }
  return (
    <>
      <Markdown>{c.bodyMd}</Markdown>
      <button className="link" onClick={() => setText(c.bodyMd)}>Edit</button>
      <button className="link" onClick={() => act(`/comments/${c.id}`, 'DELETE')}>Delete</button>
    </>
  )
}

export function AddEmail() {
  const [sent, setSent] = useState(false)
  const [message, setMessage] = useState('')

  async function submit(e) {
    e.preventDefault()
    const f = e.target.elements
    const body = { email: f.email.value, password: f.password.value }
    setMessage('')
    try {
      await refresh()
      if (!sent) { await api('/auth/add-email', 'POST', body); setSent(true) }
      else { await api('/auth/verify-otp', 'POST', { ...body, otp: f.otp.value }); setMessage('Email login added') }
    } catch (err) { setMessage(err.message) }
  }

  return (
    <main className="scroll">
      <h1>Add email login</h1>
      <form className="panel" onSubmit={submit}>
        <input name="email" type="email" required placeholder="Email" />
        <input name="password" type="password" required minLength="8" placeholder="New password" />
        {sent && <input name="otp" required placeholder="6-digit code" />}
        <button className="primary">{sent ? 'Verify code' : 'Send code'}</button>
      </form>
      {message && <p role="status">{message}</p>}
    </main>
  )
}
