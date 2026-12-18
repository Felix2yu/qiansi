import { ApiError as TransportApiError, createHttpClient } from './http-client';
import type { RequestOptions } from './http-client';

// 传输层统一走前端治理标准副本（.github/scripts/sync-web-preset.py 逐字节同步，勿手改副本）。
// 业务契约仍留在本文件：Bearer 令牌注入、{error} envelope、204/空体归一。
const httpClient = createHttpClient({
  // 后端错误统一是 {"error": "中文原因"}；取不到时退回 statusText，再不行给中文兜底
  resolveErrorMessage: (ctx) => {
    if (ctx.jsonOk && ctx.json && typeof ctx.json === 'object' && 'error' in ctx.json) {
      const msg = (ctx.json as { error: unknown }).error;
      if (typeof msg === 'string' && msg) return msg;
    }
    return undefined;
  },
  fallbackErrorMessage: (ctx) => ctx.response.statusText || `请求失败（HTTP ${ctx.status}）`
});

export const API = (() => {
  const base = '';
  // 若服务端启用了 QIANSI_TOKEN，需要在前端保存同一个令牌
  function authHeaders(): Record<string, string> {
    const t = localStorage.getItem('q_token') || '';
    return t ? { Authorization: 'Bearer ' + t } : {};
  }
  async function req<T>(path: string, init: RequestOptions = {}): Promise<T> {
    try {
      return await httpClient.request<T>(base + path, {
        ...init,
        headers: { ...authHeaders(), ...(init.headers || {}) }
      });
    } catch (err) {
      // 上层（toast.fail / 页面 catch）只消费普通 Error 的 message，传输层 ApiError 在这里转回
      if (err instanceof TransportApiError) throw new Error(err.message, { cause: err });
      throw err;
    }
  }
  const headers = () => ({ 'Content-Type': 'application/json' });

  // 令牌模式下，<img src="/uploads/…"> 和「点链接直接下载」都带不上自定义请求头，
  // 只认令牌的鉴权会让头像裂图、导出 401。用一次带令牌的 POST 换一枚只读会话
  // cookie（服务端只让它放行 GET/HEAD），这些浏览器自发起的请求才走得通。
  async function ensureSession(): Promise<boolean> {
    if (!localStorage.getItem('q_token')) return true;
    try {
      const res = await fetch(base + '/api/v1/auth/session', {
        method: 'POST',
        headers: authHeaders()
      });
      return res.ok;
    } catch {
      return false;
    }
  }

  // 下载走 fetch 而不是 <a href>：既能在令牌模式下显式带头，也能把服务端的错误
  // （令牌不对、快照失败）报回来，而不是让当前页跳成一个错误页、看起来像「已经导出了」。
  async function download(path: string, filename = ''): Promise<void> {
    const res = await fetch(base + path, { headers: authHeaders() });
    if (!res.ok) {
      let msg = res.statusText;
      try {
        msg = (await res.json()).error || msg;
      } catch {
        /* 非 JSON 响应体，沿用 statusText */
      }
      throw new Error(msg);
    }
    const cd = res.headers.get('Content-Disposition') || '';
    const name = filename || cd.match(/filename="?([^";]+)"?/)?.[1] || 'download';
    const url = URL.createObjectURL(await res.blob());
    const a = document.createElement('a');
    a.href = url;
    a.download = name;
    document.body.appendChild(a);
    a.click();
    a.remove();
    // 马上 revoke 会掐断刚开始的下载，留出读取 blob 的时间
    setTimeout(() => URL.revokeObjectURL(url), 30000);
  }

  return {
    get: <T>(p: string) => req<T>(p),
    post: <T>(p: string, body: any, options?: RequestOptions) =>
      req<T>(p, {
        ...options,
        method: 'POST',
        headers: headers(),
        body: JSON.stringify(body)
      }),
    // multipart 上传：不能预设 Content-Type，边界交给浏览器；默认也不套 30s 超时
    postForm: <T>(p: string, form: FormData, options?: RequestOptions) =>
      req<T>(p, { timeoutMs: 0, ...options, method: 'POST', body: form }),
    put: <T>(p: string, body: any) =>
      req<T>(p, { method: 'PUT', headers: headers(), body: JSON.stringify(body) }),
    delete: <T>(p: string, body?: any) =>
      req<T>(p, {
        method: 'DELETE',
        ...(body ? { headers: headers(), body: JSON.stringify(body) } : {})
      }),
    authHeaders,
    ensureSession,
    download
  };
})();

export type Person = {
  id: string;
  name: string;
  family_name?: string;
  given_name?: string;
  nickname?: string;
  gender?: string;
  birthday?: string;
  birthday_is_lunar?: boolean;
  avatar_attachment_id?: string;
  phone?: string;
  wechat?: string;
  location?: string;
  notes?: string;
  grade: number;
  category_ids?: number[];
  categories?: PersonCategory[];
  archived?: boolean;
  /** macOS 联系人.app 的 UID：vCard 导入去重靠它，编辑时必须原样带回 */
  x_abuid?: string;
  created_at: string;
  updated_at: string;
  intimacy?: number;
  /** 认识来源：通过谁认识；空 = 与我直接认识 */
  introduced_by_person_id?: string;
  /** 仅详情接口带回引荐人姓名 */
  introduced_by_name?: string;
  /** 仅关系图接口批量带回 */
  tags?: Tag[];
  /** 往来小结：随出去/收到/净额/最近接触。没有任何礼金与接触记录的人不带 */
  stats?: PersonStats;
};
/** 按人的往来对照（后端 store.PersonStats） */
export type PersonStats = {
  gift_out_fen: number;
  gift_in_fen: number;
  net_fen: number;
  last_contact?: string;
  /** 见面口径只统计「算见面」的往来类型，与 last_contact（往来/对话/记账取最晚）不是一回事 */
  meeting_count: number;
  last_meeting?: string;
  avg_meeting_gap_days?: number;
};
export type Event = {
  id: string;
  title: string;
  type_id?: number;
  type_name?: string;
  type_color?: string;
  event_date: string;
  location?: string;
  locations?: string[];
  has_gift?: boolean;
  gift?: string;
  summary?: string;
  created_at: string;
  updated_at: string;
  participants?: Person[];
  expense_fen?: number;
  expense_person_id?: string;
  expenses?: Transaction[];
  /** 表单认领的开销明细（可多笔：晚饭/门票…）；与手工挂账的 expenses 列表不同 */
  form_expenses?: EventFormExpense[];
  /** 关联的货殖账单（1:N）。有账单时 expense_fen 是账单之和，手填金额不再计入 */
  bills?: EventBill[];
  bill_count?: number;
  /** 事件自带的那笔礼金（N2），金额/方向/归属都是 transactions 的投影 */ gift_transaction_id?: string;
  gift_amount_fen?: number;
  gift_direction?: 'out' | 'in' | string;
  gift_person_id?: string;
  /** 事件认领的第一笔表单开销（兼容字段；多笔见 form_expenses） */ expense_transaction_id?: string;
};

/** 往来表单里的一行开销明细（金额单位：分） */
export type EventFormExpense = {
  id?: string;
  person_id: string;
  amount_fen: number;
  title?: string;
  occurred_at?: string;
  person_name?: string;
};

/** 往来关联的一条货殖账单（快照）。账单本体在货殖，删除请去货殖操作。 */
export type EventBill = {
  id: string;
  event_id: string;
  remote_id: string;
  remote_base?: string;
  amount_fen: number;
  type?: string;
  tx_date?: string;
  description?: string;
  category_name?: string;
  account_name?: string;
  book_name?: string;
  created_at: string;
  synced_at: string;
};

/** 货殖账单搜索结果里的一项（金额单位为分，与牵丝一致） */
export type HuozhiBill = {
  id: number;
  amount_fen: number;
  type: string;
  tx_date: string;
  description: string;
  merchant?: string;
  location?: string;
  category_name?: string;
  account_name?: string;
  book_name?: string;
};

export type HuozhiSearchResult = {
  items: HuozhiBill[];
  total: number;
  page: number;
  page_size: number;
  base: string;
};

export type HuozhiStatus = {
  configured: boolean;
  ok: boolean;
  base?: string;
  error?: string;
};
export type Memo = {
  id: string;
  person_id?: string;
  person_name?: string;
  speaker: string;
  content: string;
  said_at: string;
  is_promise: boolean;
  due_date?: string;
  status: string;
  created_at: string;
};
export type Transaction = {
  id: string;
  person_id: string;
  kind: string;
  direction: string;
  amount_fen: number;
  title?: string;
  occurred_at: string;
  due_date?: string;
  settled: boolean;
  settled_at?: string;
  created_at: string;
  person_name?: string;
  repaid_fen?: number;
  event_id?: string;
  event_title?: string;
};
export type Anniversary = {
  id: string;
  person_id?: string;
  title: string;
  date: string;
  is_lunar: boolean;
  repeat_yearly: boolean;
  remind_days: string;
  created_at: string;
  person_name?: string;
  next_date?: string;
  days_until?: number | null;
};
export type Reminder = {
  id: string;
  person_id?: string;
  ref_type: string;
  ref_id?: string;
  title: string;
  due_at: string;
  status: string;
  created_at: string;
  completed_at?: string;
  person_name?: string;
};
export type Category = {
  id: number;
  name: string;
  color: string;
  icon: string;
  sort_order: number;
};
/** 挂在人头上的圈子（读路径），颜色用来在列表和图谱上认圈子 */
export type PersonCategory = { id: number; name: string; color: string };
export type Tag = { id: number; name: string; color: string };
export type EventType = {
  id: number;
  name: string;
  color: string;
  icon: string;
  is_default: boolean;
  sort_order: number;
  /** 这类往来算不算一次「见面」；关掉后不计入见面间隔与统计（后端迁移 017） */
  is_meeting: boolean;
};
export type Dashboard = {
  total_people: number;
  total_events: number;
  upcoming_days7: number;
  due_today: number;
  lend_fen: number;
  borrow_fen: number;
  pending_promises: number;
};
export type GradeDist = { grade: number; count: number };
export type Suggestion = {
  type: string;
  person_id?: string;
  person_name?: string;
  message: string;
};
export type Relationship = {
  id: string;
  from_person_id: string;
  to_person_id: string;
  type: string;
  remark?: string;
  created_at: string;
  from_name?: string;
  to_name?: string;
};
export type TimelineItem = {
  date: string;
  type: string;
  title: string;
  person_id?: string;
  person_name?: string;
  /** 仅 event 类型带回：距上一场「算见面」的往来隔了几天（最早一场不带） */
  gap_days?: number;
  id: string;
};
/** 见面总览的一行（后端 store.MeetingOverviewRow），最久没见的排最前 */
export type MeetingOverviewRow = {
  person_id: string;
  name: string;
  grade: number;
  meeting_count: number;
  last_meeting: string;
  days_since_last: number;
  avg_gap_days?: number;
};
/** 认识路径的一跳，edge_types 是「上一跳 → 这一跳」之间的关系类型 */
export type IntroHop = { id: string; name: string; edge_types: string[] };
export type IntroPath = {
  chain: IntroHop[];
  reaches_self: boolean;
  broken: boolean;
  cyclic: boolean;
  direct_types: string[];
};
export type Repayment = {
  id: string;
  transaction_id: string;
  amount_fen: number;
  occurred_at: string;
  note?: string;
};
export type PersonField = {
  id: string;
  person_id: string;
  label: string;
  value?: string;
  sort_order?: number;
};
export type BackupItem = { name: string; size: number; time: string };
/** 自动备份配置（与后端 internal/backup.Schedule 一一对应） */
export type BackupSchedule = {
  enabled: boolean;
  frequency: 'daily' | 'weekly' | 'custom';
  at: string; // "HH:MM"，daily/weekly 生效
  weekday: number; // 0=周日 … 6=周六，weekly 生效
  every_min: number; // 自定义间隔（分钟）
  keep: number; // 归档保留份数
};
/** 自动备份状态：配置 + 执行结果 */
export type BackupStatus = {
  schedule: BackupSchedule;
  enabled: boolean;
  label: string; // 周期中文描述
  next_run: string; // RFC3339，空串表示未排期
  next_run_in: string; // 倒计时
  next_hint: string; // 例如"每天 04:00 执行"
  last_run: string; // RFC3339，从未执行过则空串
  last_path: string;
  last_error: string; // 上次失败原因
  keep: number;
  backups_dir: string;
};
export type TrendPoint = { day: string; score: number };
export type SearchResult = {
  type: string;
  id: string;
  title: string;
  subtitle?: string;
  date?: string;
  path: string;
};
// ===== 枚举本地化：后端存英文，界面统一显示中文 =====
export const KIND_LABEL: Record<string, string> = {
  loan: '借还',
  gift: '礼物',
  expense: '花销',
  other: '其它'
};
export const DIRECTION_LABEL: Record<string, string> = { out: '我支出', in: '我收入' };
export const MEMO_STATUS_LABEL: Record<string, string> = {
  open: '待办中',
  fulfilled: '已兑现',
  broken: '未兑现'
};
export const REF_TYPE_LABEL: Record<string, string> = {
  custom: '手动',
  anniversary: '纪念日',
  birthday: '生日',
  memo: '对话',
  transaction: '金钱',
  promise: '承诺'
};
export const TIMELINE_LABEL: Record<string, string> = {
  event: '往来',
  memo: '对话',
  transaction: '金钱',
  anniversary: '纪念日'
};
export const SEARCH_LABEL: Record<string, string> = {
  person: '人物',
  event: '往来',
  memo: '对话',
  transaction: '金钱',
  anniversary: '纪念日'
};
export const RELATION_TYPES = ['家人', '亲戚', '朋友', '同学', '同事', '邻居', '合作伙伴', '其它'];

/** 性别的码值与配色：库里只存 M / F（空 = 未填），编辑控件和头像底色共用这一份定义 */
export const GENDER_OPTIONS = [
  { code: 'M', label: '男', color: '#0284c7' },
  { code: 'F', label: '女', color: '#ec4899' }
] as const;

const genderOption = (g?: string) => GENDER_OPTIONS.find((o) => o.code === g);

export const genderLabel = (g?: string) => genderOption(g)?.label || '';

/** 头像底色：男蓝女粉，没填性别的人保持原来的主题色 */
export const avatarBg = (g?: string) => genderOption(g)?.color || 'var(--q-theme)';

export const yuan = (fen: number) => (fen / 100).toFixed(2);

/** 列表卡片用的紧凑金额：整元去掉小数，一行里全是 .00 反而看不清 */
export const yuanShort = (fen: number) => {
  const v = fen / 100;
  return Number.isInteger(v) ? String(v) : v.toFixed(2);
};

/** 净额的说法：不写正负号，「净随出 500」比「+500」不容易读反 */
export function netLabel(fen: number): string {
  if (fen > 0) return `净随出 ¥${yuanShort(fen)}`;
  if (fen < 0) return `净收 ¥${yuanShort(-fen)}`;
  return '持平';
}

/** 距今多少天（按本地日界，超过 30 天不再倒数） */
export function daysSince(day?: string): number | null {
  if (!day) return null;
  const [y, m, d] = day.slice(0, 10).split('-').map(Number);
  if (!y || !m || !d) return null;
  const then = new Date(y, m - 1, d);
  const now = new Date();
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  return Math.round((today.getTime() - then.getTime()) / 86400000);
}

/** 「最近一次接触」的口吻 */
export function contactAgo(day?: string): string {
  if (!day) return '';
  const n = daysSince(day);
  if (n === null) return day;
  if (n <= 0) return '今天';
  if (n === 1) return '昨天';
  if (n < 30) return `${n} 天前`;
  return day.slice(0, 10);
}

/** 亲密度档位的写法：5 级最亲密（♥ 越多越近），0 级没填 */
export const gradeLabel = (grade: number) => (grade > 0 ? '♥'.repeat(grade) : '未设置');

/** 元字符串转分；非法输入返回 0，避免把 NaN 写进库 */
export function toFen(input: string | number): number {
  const n = typeof input === 'number' ? input : parseFloat(String(input || '').trim());
  if (!isFinite(n) || n <= 0) return 0;
  return Math.round(n * 100);
}

/** 本地日期 YYYY-MM-DD（不用 toISOString，那是 UTC，会差一天） */
export function todayLocal(): string {
  const d = new Date();
  const p = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}
