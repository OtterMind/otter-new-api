import { mountFooter } from './wordmark.js'

const footer = document.querySelector('.brand-footer')
const siteHeader = document.querySelector('.site-header')
new IntersectionObserver(
  ([entry]) => {
    siteHeader.style.visibility = entry.isIntersecting ? 'hidden' : ''
  },
  { rootMargin: '0px 0px -94% 0px' }
).observe(footer)
mountFooter(footer)
