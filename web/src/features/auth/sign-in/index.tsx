/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useSearch } from '@tanstack/react-router'

import { useStatus } from '@/hooks/use-status'

import { NubaseAuthLayout } from '../components/NubaseAuthLayout'
import { TermsFooter } from '../components/terms-footer'
import { UserAuthForm } from './components/user-auth-form'

export function SignIn() {
  const { redirect } = useSearch({ from: '/(auth)/sign-in' })
  const { status } = useStatus()

  return (
    <NubaseAuthLayout
      mode='sign-in'
      canRegister={
        !status?.self_use_mode_enabled && status?.register_enabled !== false
      }
    >
      <UserAuthForm redirectTo={redirect} />
      <TermsFooter variant='sign-in' status={status} className='text-center' />
    </NubaseAuthLayout>
  )
}
