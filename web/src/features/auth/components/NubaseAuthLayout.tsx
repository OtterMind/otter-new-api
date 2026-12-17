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
import { Link } from '@tanstack/react-router'
import { createInstance } from 'i18next'
import { useEffect, useRef, type ReactNode } from 'react'
import { I18nextProvider } from 'react-i18next'

import zhCN from '@/i18n/locales/zh.json'

import { mountFooter } from '../../../../public/landing/wordmark.js'

import '../../../../public/landing/footer.css'
import '@/styles/nubase-auth.css'
import { mountAuthMap } from '../lib/auth-map'

// Keep the public forms Chinese without changing the user's dashboard language.
const chinese = createInstance()
void chinese.init({
  lng: 'zhCN',
  resources: { zhCN },
  nsSeparator: false,
  initAsync: false,
  interpolation: { escapeValue: false },
})

type Props = {
  mode: 'sign-in' | 'sign-up'
  canRegister?: boolean
  children: ReactNode
}

export function NubaseAuthLayout(props: Props) {
  const map = useRef<HTMLCanvasElement>(null)
  const footer = useRef<HTMLElement>(null)
  const login = props.mode === 'sign-in'
  const title = login ? '登录' : '创建账户'
  useEffect(() => {
    if (!window.CanvasRenderingContext2D || !window.IntersectionObserver) return
    const stopMap = map.current && mountAuthMap(map.current)
    const stopFooter = footer.current && mountFooter(footer.current)
    return () => {
      stopMap?.()
      stopFooter?.()
    }
  }, [])
  return (
    <I18nextProvider i18n={chinese}>
      <div lang='zh-CN' dir='ltr'>
        <main className='nubase-auth'>
          <div className='auth-map' aria-hidden='true'>
            <canvas ref={map} />
          </div>
          <a className='auth-back' href='/'>
            ← 返回主页
          </a>
          <div className='auth-frame'>
            <div className='auth-card'>
              <a
                className='inline-flex items-center gap-2 text-[22px] font-bold tracking-tight'
                href='/'
              >
                <img
                  src='/landing/assets/nubase-mark.webp'
                  width='30'
                  height='30'
                  alt=''
                />
                Nubase
              </a>
              <h1 className='mt-3 mb-6 text-center text-[26px] font-semibold tracking-tight'>
                {title}
              </h1>
              <div className='space-y-6 text-left'>{props.children}</div>
            </div>
            {(!login || props.canRegister) && (
              <p className='auth-switch'>
                {login ? '没有账号？' : '已有账户？'}{' '}
                <Link to={login ? '/sign-up' : '/sign-in'}>
                  {login ? '注册' : '登录'}
                </Link>
              </p>
            )}
          </div>
        </main>
        <footer ref={footer} className='brand-footer'>
          <div className='footer-stage' aria-hidden='true'>
            <canvas data-hand='left' />
            <canvas data-hand='right' />
          </div>
          <div className='footer-directory'>
            <nav className='footer-product' aria-label='产品与开发者'>
              <a href='/#top'>主页</a>
              <a href='/#models'>探索模型</a>
              <a href='/pricing'>模型定价</a>
              <a href='/#quickstart'>快速接入</a>
              <a href='/contact'>联系我们</a>
            </nav>
            <nav className='footer-resources' aria-label='Nubase 资源'>
              <a href='/docs/zh-CN/'>API 文档 ↗</a>
              <a href='/dashboard'>进入控制台 ↗</a>
            </nav>
          </div>
          <div className='footer-credit'>
            © 2026
            <br />
            Nubase
            <br />
            大模型 API 平台
          </div>
          <div className='footer-word' aria-hidden='true'>
            <span>Nubase</span>
          </div>
        </footer>
      </div>
    </I18nextProvider>
  )
}
