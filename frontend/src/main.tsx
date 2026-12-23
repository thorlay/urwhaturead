import { StrictMode, lazy, Suspense } from 'react'
import { createRoot } from 'react-dom/client'
import './index.css'
import App from './App.tsx'

const RankingLab = lazy(() => import('./components/ranking-lab'))

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    {window.location.pathname.replace(/\/$/, '') === '/ranking-lab'
      ? <Suspense fallback="正在打开盲评…"><RankingLab /></Suspense>
      : <App />}
  </StrictMode>,
)
