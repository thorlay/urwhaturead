import { useEffect, useState, type FormEvent } from 'react'
import { ArrowLeft, ArrowUpRight, Check, Download } from 'lucide-react'
import { adminLogin, rankingRequest } from '../api'
import './ranking-lab.css'

type Card = {
  ID: number; Day: string; Source: string; Title: string; Link: string; Excerpt: string
  Score: number | null; Known: boolean; Follow: boolean
}
const labels = ['噪音', '忽略', '有趣', '值得读', '必须知道']
const rated = (c: Card) => c.Score !== null
const pending = (c: Card) => !rated(c)

export default function RankingLab() {
  const [cards, setCards] = useState<Card[]>([])
  const [index, setIndex] = useState(-1)
  const [history, setHistory] = useState<number[]>([])
  const [known, setKnown] = useState(false)
  const [follow, setFollow] = useState(false)
  const [busy, setBusy] = useState(false)
  const [login, setLogin] = useState(false)
  const [error, setError] = useState('')
  const card = cards[index]
  const days = [...new Set(cards.map(c => c.Day))]
  const done = cards.filter(rated).length

  function select(i: number, list: Card[], remember = true) {
    if (remember && index >= 0 && index !== i) setHistory(h => [...h, index])
    setIndex(i)
    setKnown(list[i]?.Known ?? false)
    setFollow(list[i]?.Follow ?? false)
    setError('')
  }
  useEffect(() => {
    let active = true
    rankingRequest<{ cards: Card[] }>('start', 'POST').then(({ cards }) => {
      if (!active) return
      setCards(cards)
      setIndex(cards.findIndex(pending))
    }).catch(e => {
      if (!active) return
      if (e.message === 'admin authentication required') setLogin(true)
      else setError(e.message)
    })
    return () => { active = false }
  }, [])

  async function authenticate(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    const form = new FormData(e.currentTarget)
    setBusy(true)
    try {
      await adminLogin(String(form.get('username')), String(form.get('password')))
      window.localStorage.removeItem('quick_admin_token')
      window.location.reload()
    } catch { setError('登录失败，请检查账号和密码。') }
    finally { setBusy(false) }
  }
  async function save(score: number) {
    if (!card || busy) return
    setBusy(true)
    const change = { Score: score, Known: known, Follow: follow }
    try {
      await rankingRequest('feedback/' + card.ID, 'PUT', change)
      const next = cards.map(c => c.ID === card.ID ? { ...c, ...change } : c)
      setCards(next)
      const after = next.findIndex((c, i) => i > index && pending(c))
      select(after >= 0 ? after : next.findIndex(pending), next)
    } catch { setError('本条未保存，请检查网络或登录状态后重试。') }
    finally { setBusy(false) }
  }
  function back() {
    if (!history.length) return
    select(history[history.length - 1], cards, false)
    setHistory(history.slice(0, -1))
  }
  function skip() {
    const next = cards.findIndex((c, i) => i > index && pending(c))
    const target = next < 0 ? cards.findIndex(pending) : next
    select(target, cards)
  }
  useEffect(() => {
    function key(e: KeyboardEvent) {
      if (e.repeat || busy || !card || e.altKey || e.metaKey || e.ctrlKey) return
      if (['-', '0', '1', '2', '3'].includes(e.key)) void save(e.key === '-' ? -1 : Number(e.key))
      if (e.key === 'ArrowLeft') back()
      if (e.key === 'ArrowRight') skip()
    }
    window.addEventListener('keydown', key)
    return () => window.removeEventListener('keydown', key)
  })
  async function download() {
    if (done < cards.length && !window.confirm('导出文件包含真实排名。盲评结束前建议不要查看。继续导出？')) return
    try {
      const data = await rankingRequest('export', 'GET')
      const a = document.createElement('a')
      a.href = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' }))
      a.download = 'ranking-lab.json'
      a.click()
      setTimeout(() => URL.revokeObjectURL(a.href), 1000)
    } catch { setError('导出失败，请重试。') }
  }
  const daily = cards.filter(c => c.Day === card?.Day)
  return <main className="ranking">
    <header><a href="/"><ArrowLeft size={16}/> 阅读器</a><strong>Ranking Lab</strong>
      <button disabled={!cards.length || busy} onClick={download}><Download size={15}/> 导出 JSON</button>
    </header>
    {error && <p role="alert">{error} <button onClick={() => location.reload()}>重新加载</button></p>}
    {login ? <form onSubmit={authenticate}><h1>管理员登录</h1>
      <input name="username" autoComplete="username" aria-label="用户名" placeholder="用户名" required />
      <input name="password" autoComplete="current-password" aria-label="密码" type="password" placeholder="密码" required />
      <button disabled={busy}>进入盲评</button></form>
    : !cards.length ? !error && <p>正在载入本周样本…</p> :
    <>
      <section><div className="rl-line"><h1>阅读价值盲评</h1><span aria-live="polite">{done} / {cards.length} 已保存</span></div>
        <nav aria-label="按日期选择">{days.map(day => {
          const group = cards.filter(c => c.Day === day)
          return <button key={day} disabled={busy} aria-pressed={day === card?.Day}
            onClick={() => select(cards.indexOf(group.find(pending) ?? group[0]), cards)}>
            {day.slice(5).replace('-', '/')}<small>{group.filter(rated).length} / {group.length}</small>
          </button>
        })}</nav>
      </section>
      {card ? <article key={card.ID}>
        <div className="rl-line"><span>{card.Source}</span>
          {/^https?:\/\//i.test(card.Link) && <a href={card.Link} target="_blank" rel="noreferrer">原文 <ArrowUpRight size={15}/></a>}
        </div>
        <h2>{card.Title}</h2><p>{card.Excerpt || '暂无摘要，请打开原文判断。'}</p>
        <fieldset disabled={busy}>
          <legend>如果当天错过这条信息，你会后悔吗？</legend>
          <div className="rl-flags">
            <label><input type="checkbox" checked={known} onChange={e => setKnown(e.target.checked)} /> 已经知道</label>
            <label><input type="checkbox" checked={follow} onChange={e => setFollow(e.target.checked)} /> 持续关注</label>
          </div>
          <div className="rl-scores">{labels.map((label, i) =>
            <button key={label} aria-pressed={card.Score === i-1} onClick={() => save(i-1)}><b>{i-1}</b>{label}</button>)}</div>
        </fieldset>
        <footer>
          <button disabled={!history.length || busy} onClick={back}>← 上一条</button>
          <small>{busy ? '正在保存…' : '打分即保存并前进 · 键盘 − / 0–3'}</small>
          <button disabled={busy || (done + 1 === cards.length && pending(card))} onClick={skip}>跳过 →</button>
        </footer>
      </article> : <article><h2><Check/> 全部标注已保存</h2><p>可导出两套排名和评分，或选择日期复查。</p></article>}
      {daily.length > 0 && <details><summary>复查当天标注 · 西雅图时间 {card.Day}</summary>
        {daily.map(c => <button key={c.ID} disabled={busy} onClick={() => select(cards.indexOf(c), cards)}>{rated(c) ? labels[Number(c.Score)+1] : '待评'} · {c.Title}</button>)}
      </details>}
    </>}
  </main>
}
