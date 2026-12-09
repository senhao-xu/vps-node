import type { Paged } from './types'

/** Hard cap so a backend regression can never spin this into an endless loop. */
const MAX_PAGES = 1000

/**
 * Page through a list endpoint until every item is loaded.
 *
 * The backend clamps `page_size` to 100 (`repo.normalizePage`), so any list
 * that feeds a dropdown, checklist, or client-side filter must request page
 * after page instead of trusting one oversized request — a `pageSize: 500`
 * silently returns only the first 100 rows and everything after that is
 * invisible to the UI (unchecked nodes, missing servers, wrong counts).
 */
export async function fetchAllPages<T>(
  fetchPage: (page: number) => Promise<Paged<T>>,
): Promise<Paged<T>> {
  const items: T[] = []
  let total = 0
  let page = 1
  while (page <= MAX_PAGES) {
    const result = await fetchPage(page)
    items.push(...result.items)
    total = result.total
    // `items.length === 0` guards against a shrinking list between requests;
    // `items.length >= total` stops once the reported total is satisfied.
    if (result.items.length === 0 || items.length >= total) break
    page += 1
  }
  return { items, total, page: 1, page_size: items.length }
}
