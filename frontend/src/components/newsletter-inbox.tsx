import { useEffect, useState, type ChangeEvent, type FormEvent } from 'react'
import { ArrowLeft, ArrowUpRight, Copy, Mail, Upload } from 'lucide-react'
import { adminLogin, getNewsletterInbox, importNewsletter, type NewsletterIssue } from '../api'
import { Button } from './ui/button'
import './newsletter-inbox.css'

export default function NewsletterInbox() {
  const [data, setData] = useState<{ address: string; issues: NewsletterIssue[] }>()
  const [needsLogin, setNeedsLogin] = useState(false)
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')
  const [working, setWorking] = useState(false)
  const [refresh, setRefresh] = useState(0)

  useEffect(() => {
    const request = new AbortController()
    async function update() {
      try {
        const next = await getNewsletterInbox(request.signal)
        if (request.signal.aborted) return
        setData(next)
        setNeedsLogin(false)
      } catch (e) {
        if (request.signal.aborted) return
        if (e instanceof Error && e.message === 'admin authentication required') {
          setData(undefined)
          setNeedsLogin(true)
        } else {
          setError('暂时无法读取邮件简报，请稍后刷新。')
        }
      }
    }
    void update()
    const timer = window.setInterval(update, 15_000)
    return () => { request.abort(); window.clearInterval(timer) }
  }, [refresh])

  async function authenticate(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const values = new FormData(event.currentTarget)
    setWorking(true)
    setError('')
    try {
      await adminLogin(String(values.get('username')), String(values.get('password')))
      window.localStorage.removeItem('quick_admin_token')
      setRefresh(value => value + 1)
    } catch {
      setError('登录失败，请检查账号和密码。')
    } finally { setWorking(false) }
  }

  async function upload(event: ChangeEvent<HTMLInputElement>) {
    const file = event.currentTarget.files?.[0]
    event.currentTarget.value = ''
    if (!file) return
    setNotice('')
    setError('')
    if (file.size > 2 * 1024 * 1024) {
      setError('请选择 2 MiB 以内的 .eml 文件。')
      return
    }
    setWorking(true)
    try {
      const result = await importNewsletter(file)
      setNotice(result.duplicate ? '这期邮件已经收录。' : '邮件已收录，正在生成简报。')
      setRefresh(value => value + 1)
    } catch (e) {
      setError(e instanceof Error && e.message.includes('too little') ? '邮件里可读取的正文太少。' : '导入失败，请检查 .eml 文件和登录状态。')
    } finally { setWorking(false) }
  }

  async function copyAddress(address: string) {
    try {
      await navigator.clipboard.writeText(address)
      setNotice('收件地址已复制。')
    } catch { setNotice('可以选中收件地址并复制。') }
  }

  return <main className="newsletter-inbox">
    <header><a href="/"><ArrowLeft size={16} />阅读流</a><h1>邮件简报</h1></header>
    {error && <p role="alert" className="newsletter-error">{error}</p>}
    {needsLogin && <form onSubmit={authenticate} className="newsletter-login">
      <h2>管理员登录</h2>
      <input name="username" placeholder="用户名" aria-label="用户名" autoComplete="username" required />
      <input name="password" placeholder="密码" aria-label="密码" type="password" autoComplete="current-password" required />
      <Button disabled={working}>打开私有收件箱</Button>
    </form>}
    {!needsLogin && !data && !error && <p>正在读取收件箱…</p>}
    {data && <>
      <section className="newsletter-address" aria-label="收件方式">
        <Mail size={21} aria-hidden="true" />
        <div>
          <h2>{data.address ? '专用收件地址' : '邮件转发待启用'}</h2>
          {data.address ? <p>{data.address}</p> : <p>可以先导入邮件文件，生成每期最多 3 条的简报。</p>}
        </div>
        {data.address && <Button variant="outline" size="sm" onClick={() => void copyAddress(data.address)}><Copy size={16} />复制地址</Button>}
        <label className="newsletter-import">
          <Upload size={16} aria-hidden="true" />导入 .eml
          <input type="file" accept=".eml,message/rfc822" aria-label="导入邮件文件" disabled={working} onChange={upload} />
        </label>
      </section>
      {notice && <p role="status">{notice}</p>}
      {data.issues.length === 0 && <p className="newsletter-empty">收到的邮件简报会显示在这里。</p>}
      {data.issues.map(issue => <article key={issue.id} className="newsletter-issue">
        <time dateTime={issue.received_at}>{new Date(issue.received_at).toLocaleDateString('zh-CN')}</time>
        <h2>{issue.subject}</h2>
        {issue.status === 'pending' && <p>正在生成 1 分钟简报…</p>}
        {issue.status === 'failed' && <p>这期邮件未能生成简报，可以重新导入或转发。</p>}
        {issue.briefing?.map((item, index) => <section key={index} className="newsletter-item">
          <h3>{item.title}</h3>
          <p><strong>发生了什么</strong> {item.what}</p>
          <p><strong>为什么值得看</strong> {item.why}</p>
          {item.views && <p><strong>主要观点</strong> {item.views}</p>}
          {item.url && /^https?:\/\//i.test(item.url)
            ? <a href={item.url} target="_blank" rel="noreferrer">阅读原文 <ArrowUpRight size={14} /></a>
            : <small>邮件未附可用原文链接</small>}
        </section>)}
      </article>)}
    </>}
  </main>
}
