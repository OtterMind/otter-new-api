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
import type { ReactNode } from 'react'

import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'

import type { ActionAvailability } from '../lib/pool-helpers'

type ButtonProps = React.ComponentProps<typeof Button>

interface ActionButtonWithReasonProps {
  availability: ActionAvailability
  busy?: boolean
  children: ReactNode
  className?: string
  onClick: () => void
  size?: ButtonProps['size']
  variant?: ButtonProps['variant']
  ariaLabel?: string
}

export function ActionButtonWithReason(props: ActionButtonWithReasonProps) {
  const isDisabled = !props.availability.allowed || Boolean(props.busy)
  const reason = props.availability.reason

  if (!isDisabled || !reason) {
    return (
      <Button
        type='button'
        size={props.size ?? 'xs'}
        variant={props.variant ?? 'outline'}
        disabled={isDisabled}
        onClick={props.onClick}
        className={props.className}
        aria-label={props.ariaLabel}
      >
        {props.children}
      </Button>
    )
  }

  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span
            tabIndex={0}
            className='focus-visible:ring-ring inline-flex cursor-not-allowed rounded-md outline-none focus-visible:ring-2'
            aria-label={
              props.ariaLabel ? `${props.ariaLabel}: ${reason}` : reason
            }
          />
        }
      >
        <Button
          type='button'
          size={props.size ?? 'xs'}
          variant={props.variant ?? 'outline'}
          disabled
          tabIndex={-1}
          className={cn('pointer-events-none', props.className)}
          aria-label={props.ariaLabel}
        >
          {props.children}
        </Button>
      </TooltipTrigger>
      <TooltipContent side='top'>{reason}</TooltipContent>
    </Tooltip>
  )
}
