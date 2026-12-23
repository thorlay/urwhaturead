import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Languages } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { translateArticle, type TranslationChunk } from '../api'
import type { ArticleDetail } from '../types'

function Paragraph({ original, translated }: { original: string; translated: string }) {
  const [source, setSource] = useState(false)
  return (
    <button
      type="button" aria-pressed={source}
      title={source ? '切换到译文' : '切换到原文'}
      className="block w-full cursor-pointer rounded-sm text-left select-text hover:bg-muted/50 focus-visible:outline-ring"
      style={{ font: 'inherit', overflowWrap: 'anywhere' }}
      onClick={() => { if (!window.getSelection()?.toString()) setSource(!source) }}
    >
      {source ? original : translated}
    </button>
  )
}

export function ArticleTranslation({ article, children }: { article: ArticleDetail; children: ReactNode }) {
  const [chunks, setChunks] = useState<TranslationChunk[]>([])
  const [visible, setVisible] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const active = useRef<AbortController | null>(null)
  useEffect(() => () => active.current?.abort(), [])

  const body = article.thread?.full_content || article.external?.content || article.content_html || article.content
  const sample = (body || '').slice(0, 1600).replace(/<[^>]*>/g, '')
  const english = (sample.match(/[a-z]/gi)?.length ?? 0) > 2 * (sample.match(/[\u4e00-\u9fff]/g)?.length ?? 0)
  if (!body || (!english && !article.title_zh)) return children

  async function start() {
    setVisible(true)
    if (busy || chunks.length === chunks[0]?.total) return
    const controller = new AbortController()
    active.current = controller
    setBusy(true)
    setError('')
    try {
      let version = ''
      for (let i = 0; ; i++) {
        const part = await translateArticle(article.id, i, version, controller.signal)
        if (controller.signal.aborted) return
        version = part.version
        setChunks(prev => i === 0 ? [part] : [...prev, part])
        if (i + 1 >= part.total) break
      }
    } catch (err) {
      if (!controller.signal.aborted) {
        setError(err instanceof Error && err.message.includes('admin authentication')
          ? '请先登录管理员账号再翻译正文。' : '翻译未完成，可重试或阅读原文。')
      }
    } finally {
      if (active.current === controller) setBusy(false)
    }
  }

  const showing = visible && chunks.length > 0
  return (
    <>
      <div className="mb-4 flex flex-wrap items-center gap-3">
        <Button type="button" variant="outline" size="sm" disabled={article.enrichment_status === 'loading'}
          onClick={() => {
            if (!visible) { void start(); return }
            active.current?.abort()
            setBusy(false)
            setVisible(false)
          }}>
          <Languages aria-hidden="true" />
          {visible ? '查看原文' : chunks.length ? '查看译文' : '翻译正文'}
        </Button>
        <span role="status" className="hint">
          {visible && (error || (busy ? (chunks.length ? `翻译中 · ${chunks.length}/${chunks[0].total}` : '正在翻译…') : '点击段落切换原文与译文'))}
        </span>
        {visible && error && <Button type="button" variant="outline" size="sm" onClick={() => void start()}>重试翻译</Button>}
      </div>
      {showing ? (
        <div className="reading-block prose grid gap-4" lang="zh-CN">
          {chunks.map((part, i) => part.original.map((original, j) =>
            <Paragraph key={`${part.version}-${i}-${j}`} original={original} translated={part.translated[j]} />
          ))}
          {chunks[0].truncated && <p className="hint">原文已截断，仅翻译已获取的部分。</p>}
        </div>
      ) : children}
    </>
  )
}
