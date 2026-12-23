import { expect, test } from '@playwright/test'

test('blind queue saves, resumes, edits and exports', async ({ page }) => {
  const cards = [1, 2].map(ID => ({
    ID, Day: '2026-12-22', Title: '事件 ' + ID, Link: 'https://example.org',
    Source: '样本', Excerpt: '摘要', Score: null, Known: false, Follow: false,
  }))
  await page.route('**/api/v1/ranking/**', route => {
    const req = route.request()
    if (req.method() === 'PUT') {
      Object.assign(cards[Number(req.url().split('/').pop()) - 1], req.postDataJSON())
      return route.fulfill({ status: 204 })
    }
    return route.fulfill({ json: { cards } })
  })
  await page.goto('/ranking-lab')
  await page.getByLabel('已经知道').check()
  await page.keyboard.press('0')
  await expect(page.getByText('事件 2', { exact: true })).toBeVisible()
  expect(cards[0]).toMatchObject({ Known: true, Score: 0 })
  await page.reload()
  await expect(page.getByText('1 / 2 已保存')).toBeVisible()
  await page.getByRole('button', { name: /值得读/ }).click()
  await expect(page.getByText('全部标注已保存')).toBeVisible()
  await page.getByRole('button', { name: /12\/22/ }).click()
  await expect(page.getByLabel('已经知道')).toBeChecked()
  await page.keyboard.press('-')
  await expect(page.getByText('全部标注已保存')).toBeVisible()
  expect(cards[0].Score).toBe(-1)
  const download = page.waitForEvent('download')
  await page.getByText('导出 JSON').click()
  expect((await download).suggestedFilename()).toBe('ranking-lab.json')
})
