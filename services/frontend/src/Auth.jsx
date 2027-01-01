import { useState } from 'react'
import { api } from './api.js'

const TITLES = { login: 'Sign in', register: 'Create account', verify: 'Enter your code' }

export default function Auth({ onDone }) {
  const [step, setStep] = useState('login')
  const [form, setForm] = useState({ email: '', password: '', displayName: '', otp: '' })
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const field = (name, label, props) => (
    <label>{label}
      <input required value={form[name]} {...props}
        onChange={e => setForm({ ...form, [name]: e.target.value })} />
    </label>
  )

  async function submit(e) {
    e.preventDefault()
    setError('')
    setBusy(true)
    const { email, password, displayName, otp } = form
    try {
      if (step === 'register') {
        await api('/auth/register', 'POST', { email, password, displayName })
        setStep('verify')
      } else {
        await api(step === 'login' ? '/auth/login' : '/auth/verify-otp', 'POST',
          step === 'login' ? { email, password } : { email, password, otp })
        await onDone()
      }
    } catch (err) {
      setError(err.message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <form className="auth" onSubmit={submit}>
      <h1>IMG Forge</h1>
      <h2>{TITLES[step]}</h2>
      {step === 'verify' ? (
        <>
          <p>We sent a 6-digit code to {form.email}.</p>
          {field('otp', 'Code', { inputMode: 'numeric', maxLength: 6, autoComplete: 'one-time-code' })}
        </>
      ) : (
        <>
          {step === 'register' && field('displayName', 'Name')}
          {field('email', 'Email', { type: 'email' })}
          {field('password', 'Password', { type: 'password', minLength: 8 })}
        </>
      )}
      {error && <p className="error" role="alert">{error}</p>}
      <button className="primary" disabled={busy}>{TITLES[step === 'verify' ? 'login' : step]}</button>
      <button type="button" className="link"
        onClick={() => { setError(''); setStep(step === 'login' ? 'register' : 'login') }}>
        {step === 'login' ? 'Create an account' : 'Back to sign in'}
      </button>
    </form>
  )
}
