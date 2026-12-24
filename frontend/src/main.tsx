import { StrictMode, lazy, Suspense } from 'react'
import { createRoot } from 'react-dom/client'
import './index.css'
import App from './App.tsx'

const RankingLab = lazy(() => import('./components/ranking-lab'))
const NewsletterInbox = lazy(() => import('./components/newsletter-inbox'))
const route = window.location.pathname.replace(/\/$/, '')

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    {route === '/ranking-lab'
      ? <Suspense fallback="正在打开盲评…"><RankingLab /></Suspense>
      : route === '/newsletter'
        ? <Suspense fallback="正在打开邮件简报…"><NewsletterInbox /></Suspense>
        : <App />}
  </StrictMode>,
)
