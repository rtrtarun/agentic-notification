// @vitest-environment jsdom
import { act, fireEvent, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../lib/api'
import { demoAuthClient, type AuthClient, type AuthStatus } from '../lib/auth'
import { renderWithProviders } from '../test/render'
import { LoginPage } from './LoginPage'

/** The demo client with only what a test cares about replaced. */
function fakeClient(overrides: Partial<AuthClient> = {}): AuthClient {
  return { ...demoAuthClient(), ...overrides }
}

function statusOf(status: Partial<AuthStatus>): AuthClient['status'] {
  return async () => ({ needsSetup: false, sso: { enabled: false }, ...status })
}

function signIn() {
  fireEvent.change(screen.getByLabelText('Email'), { target: { value: ' sam@example.com ' } })
  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'correct horse battery' } })
  fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
}

afterEach(() => window.history.replaceState(null, '', '/'))

describe('sign-in states', () => {
  it('asks for both fields before it can be sent', () => {
    renderWithProviders(<LoginPage client={fakeClient()} onSignedIn={vi.fn()} />)

    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Sign in' }).disabled).toBe(true)
  })

  it('hands over who signed in', async () => {
    const onSignedIn = vi.fn()
    const login = vi.fn(demoAuthClient().login)
    renderWithProviders(<LoginPage client={fakeClient({ login })} onSignedIn={onSignedIn} />)

    signIn()

    await vi.waitFor(() => expect(onSignedIn).toHaveBeenCalledOnce())
    expect(login).toHaveBeenCalledWith('sam@example.com', 'correct horse battery')
  })

  it.each([
    ['a wrong email or password', new ApiError('unauthorized', 'invalid email or password'), 'Incorrect email or password.'],
    ['too many attempts', new ApiError('rejected', 'too many failed attempts'), 'Too many failed attempts. Wait fifteen minutes and try again.'],
    ['no service', new ApiError('unreachable', 'network error'), 'The service could not be reached.'],
    ['a pending account', new ApiError('rejected', 'pending', 'pending'), /waiting for an admin to approve it/],
    ['a rejected sign-up', new ApiError('rejected', 'rejected', 'rejected'), /Your sign-up was not approved/],
    ['a blocked cookie', new ApiError('unauthorized', 'no cookie', 'cookie'), /your browser did not keep the session/],
  ])('explains %s and clears the password', async (_name, failure, message) => {
    const onSignedIn = vi.fn()
    const client = fakeClient({ login: () => Promise.reject(failure) })
    renderWithProviders(<LoginPage client={client} onSignedIn={onSignedIn} />)

    signIn()

    expect((await screen.findByRole('alert')).textContent).toMatch(message)
    expect(screen.getByLabelText<HTMLInputElement>('Password').value).toBe('')
    expect(onSignedIn).not.toHaveBeenCalled()
  })

  it.each([
    ['denied', 'That account is not allowed to sign in here. Ask an admin to add you.'],
    ['failed', 'Single sign-on did not complete. Try again.'],
  ])('explains a single sign-on that came back %s', (outcome, message) => {
    window.history.replaceState(null, '', `/?signin=${outcome}`)
    renderWithProviders(<LoginPage client={fakeClient()} onSignedIn={vi.fn()} />)

    expect(screen.getByRole('alert').textContent).toBe(message)
  })

  it('links to single sign-on when the service offers it', async () => {
    const client = fakeClient({ status: statusOf({ sso: { enabled: true, name: 'Acme', startPath: '/api/auth/oidc/start' } }) })
    renderWithProviders(<LoginPage client={client} onSignedIn={vi.fn()} />)

    const link = await screen.findByRole('link', { name: 'Sign in with Acme' })
    expect(link.getAttribute('href')).toBe('http://localhost:8080/api/auth/oidc/start')
  })

  it('says when no account exists yet', async () => {
    renderWithProviders(<LoginPage client={fakeClient({ status: statusOf({ needsSetup: true }) })} onSignedIn={vi.fn()} />)

    await screen.findByText(/No accounts exist yet/)
  })

  it('takes a request for access when sign-up is on', async () => {
    const signup = vi.fn(async () => {})
    renderWithProviders(<LoginPage client={fakeClient({ signup })} onSignedIn={vi.fn()} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Ask for access' }))
    fireEvent.change(screen.getByLabelText('Email'), { target: { value: 'new@example.com' } })
    // The label of this field also holds the help text, so match its start.
    fireEvent.change(screen.getByLabelText(/^Password/), { target: { value: 'correct horse battery' } })
    fireEvent.change(screen.getByLabelText('Repeat new password'), { target: { value: 'correct horse battery' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send request' }))

    await screen.findByRole('heading', { name: 'Request received' })
    expect(signup).toHaveBeenCalledWith('new@example.com', '', 'correct horse battery')
  })

  it('offers no sign-up when the service has it off', async () => {
    const status = vi.fn(statusOf({ signup: false }))
    renderWithProviders(<LoginPage client={fakeClient({ status })} onSignedIn={vi.fn()} />)

    await vi.waitFor(() => expect(status).toHaveBeenCalled())
    await act(async () => {})
    expect(screen.queryByRole('button', { name: 'Ask for access' })).toBeNull()
  })
})
