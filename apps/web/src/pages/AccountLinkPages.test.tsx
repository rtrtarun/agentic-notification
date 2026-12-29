// @vitest-environment jsdom
import { fireEvent, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { ApiError } from '../lib/api'
import { demoAuthClient, type AuthClient } from '../lib/auth'
import { LoginPage } from '../components/LoginPage'
import { renderWithProviders } from '../test/render'
import ResetPasswordPage from './ResetPasswordPage'
import VerifyEmailPage from './VerifyEmailPage'

function fakeClient(overrides: Partial<AuthClient> = {}): AuthClient {
  return { ...demoAuthClient(), ...overrides }
}

const invalidLink = () => Promise.reject(new ApiError('rejected', 'this link is invalid or has expired'))

function type(label: string | RegExp, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } })
}

describe('reset password screen', () => {
  const fill = () => {
    type(/^New password/, 'a brand new password')
    type('Repeat new password', 'a brand new password')
    fireEvent.click(screen.getByRole('button', { name: 'Set the password' }))
  }

  it('sends the token from the address', async () => {
    const confirmPasswordReset = vi.fn(async () => {})
    renderWithProviders(<ResetPasswordPage client={fakeClient({ confirmPasswordReset })} onDone={vi.fn()} />, { route: '/reset-password?token=abc' })

    fill()

    await screen.findByText(/Your password is changed/)
    expect(confirmPasswordReset).toHaveBeenCalledWith('abc', 'a brand new password')
  })

  it('explains a link that no longer works', async () => {
    renderWithProviders(<ResetPasswordPage client={fakeClient({ confirmPasswordReset: invalidLink })} onDone={vi.fn()} />, { route: '/reset-password?token=abc' })

    fill()

    expect((await screen.findByRole('alert')).textContent).toMatch('not valid or has expired')
  })

  it('offers no form without a token', () => {
    renderWithProviders(<ResetPasswordPage client={fakeClient()} onDone={vi.fn()} />, { route: '/reset-password' })

    expect(screen.queryByRole('button', { name: 'Set the password' })).toBeNull()
    expect(screen.getByRole('alert').textContent).toMatch('not valid')
  })
})

describe('verify email screen', () => {
  it('uses the link only when the person asks', async () => {
    const verifyEmail = vi.fn(async () => {})
    renderWithProviders(<VerifyEmailPage client={fakeClient({ verifyEmail })} onDone={vi.fn()} />, { route: '/verify-email?token=abc' })
    expect(verifyEmail).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'Confirm my email address' }))

    await screen.findByText(/Your email address is verified/)
    expect(verifyEmail).toHaveBeenCalledWith('abc')
  })

  it('explains a link that no longer works', async () => {
    renderWithProviders(<VerifyEmailPage client={fakeClient({ verifyEmail: invalidLink })} onDone={vi.fn()} />, { route: '/verify-email?token=abc' })

    fireEvent.click(screen.getByRole('button', { name: 'Confirm my email address' }))

    expect((await screen.findByRole('alert')).textContent).toMatch('not valid or has expired')
  })
})

describe('sign-in screen account links', () => {
  it('asks for a reset link from "Forgot your password?"', async () => {
    const requestPasswordReset = vi.fn(async () => {})
    renderWithProviders(<LoginPage client={fakeClient({ requestPasswordReset })} onSignedIn={vi.fn()} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Forgot your password?' }))
    type('Email', ' sam@example.com ')
    fireEvent.click(screen.getByRole('button', { name: 'Send the link' }))

    await screen.findByText(/If that address has an account/)
    expect(requestPasswordReset).toHaveBeenCalledWith('sam@example.com')
  })

  it('hides the reset link when the service has no password reset', async () => {
    const status = vi.fn(async () => ({ needsSetup: false, signup: true, passwordReset: false, sso: { enabled: false } }))
    renderWithProviders(<LoginPage client={fakeClient({ status })} onSignedIn={vi.fn()} />)

    await screen.findByRole('button', { name: 'Ask for access' })
    expect(screen.queryByRole('button', { name: 'Forgot your password?' })).toBeNull()
  })

  it('offers a new verification link to an unverified account', async () => {
    const resendVerification = vi.fn(async () => {})
    const login = () => Promise.reject(new ApiError('rejected', 'verify your email address before you sign in', 'unverified'))
    renderWithProviders(<LoginPage client={fakeClient({ login, resendVerification })} onSignedIn={vi.fn()} />)

    type('Email', 'new@example.com')
    type('Password', 'correct horse battery')
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Send the link again' }))

    await screen.findByText(/If this address needs a link/)
    expect(resendVerification).toHaveBeenCalledWith('new@example.com')
  })
})
