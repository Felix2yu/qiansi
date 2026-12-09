import { replace } from './router';

/**
 * 列表页的状态续接：筛选条件写进 URL，滚动位置写进 sessionStorage。
 * 从列表点进详情再返回时，搜索词、筛选、已加载页数与滚动位置都还在。
 */

/** 读取当前 URL 上的查询参数（首帧与后退恢复共用） */
export function urlQuery(key: string): string {
  return new URLSearchParams(location.search).get(key) || '';
}

export function urlInt(key: string): number {
  const n = Number(urlQuery(key));
  return Number.isFinite(n) && n > 0 ? Math.floor(n) : 0;
}

/**
 * 把非默认筛选写回 URL（replaceState，不产生历史记录）。
 * 空串 / 0 视为默认值，不写进地址栏，保持 /people 这样的干净链接。
 */
export function syncQuery(
  path: string,
  params: Record<string, string | number | undefined | null>
) {
  const qs = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === null || v === '' || v === 0) continue;
    qs.set(k, String(v));
  }
  const search = qs.toString();
  replace(search ? `${path}?${search}` : path);
}

function scrollKey(): string {
  return 'qiansi:scroll:' + location.pathname + location.search;
}

/**
 * 滚动时记下位置。必须在滚动发生时取 key——组件销毁时 location 已经切到
 * 详情页，那时再取会把列表的位置存到详情的键上。
 */
export function trackScroll() {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const onScroll = () => {
    clearTimeout(timer);
    timer = setTimeout(() => {
      try {
        sessionStorage.setItem(scrollKey(), String(window.scrollY));
      } catch {
        // 隐私模式禁用 sessionStorage：位置记不住不影响功能
      }
    }, 150);
  };
  window.addEventListener('scroll', onScroll, { passive: true });
  return () => {
    window.removeEventListener('scroll', onScroll);
    clearTimeout(timer);
  };
}

/** 数据加载完后恢复上次的位置 */
export function restoreScroll() {
  let saved = '';
  try {
    saved = sessionStorage.getItem(scrollKey()) || '';
  } catch {
    return;
  }
  if (!saved) return;
  requestAnimationFrame(() => window.scrollTo(0, Number(saved) || 0));
}
