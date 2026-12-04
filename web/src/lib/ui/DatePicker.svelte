<script lang="ts">
  import { onDestroy } from 'svelte';
  import {
    CalendarDays,
    ChevronsLeft,
    ChevronLeft,
    ChevronRight,
    ChevronsRight,
    X
  } from '@lucide/svelte';
  import { todayStr } from '../today.svelte';

  // 日期选择控件：替换原生 type="date"。原生日历又小又只能一月一月翻，
  // 移动端（PWA 场景）点开空字段再按「完成」还会被隐式填成今天——
  // 这里的值只来自显式点选/手打，空值永远保持空值。
  // 浮层范式与 PersonPicker 一致：relative 包裹 + absolute 面板 + data-esc-owner + 外点关闭。
  let {
    value = $bindable(''),
    placeholder = '选择日期',
    clearable = true,
    min = '',
    max = '',
    compact = false,
    onchange
  }: {
    value?: string;
    placeholder?: string;
    /** 必选的场景不给清除按钮 */
    clearable?: boolean;
    /** 可选范围约束（YYYY-MM-DD），界外的日子禁选 */
    min?: string;
    max?: string;
    /** 筛选工具条里的小号样式（与邻居 !py-2 对齐） */
    compact?: boolean;
    onchange?: (v: string) => void;
  } = $props();

  let open = $state(false);
  let view = $state<'days' | 'months' | 'years'>('days');
  let viewY = $state(2000);
  let viewM = $state(0); // 0 起始
  // 手打框的草稿：跟着 value 走，输入时可本地覆盖，blur/Enter 时归一化回填
  let text = $derived(value);
  let flip = $state(false); // 右侧放不下时改右对齐
  let cur = $state(''); // 键盘光标所在日（YYYY-MM-DD）
  let wrap: HTMLDivElement | undefined = $state();
  let box: HTMLDivElement | undefined = $state();
  let panel: HTMLDivElement | undefined = $state();
  let inputEl: HTMLInputElement | undefined = $state();

  const POP_W = 280; // 与 .q-cal 的 17.5rem 一致，打开时判断要不要右对齐
  // 触屏设备不弹软键盘：点输入框只开日历纯点选；桌面仍可手打
  const coarse = typeof matchMedia === 'function' && matchMedia('(pointer: coarse)').matches;

  const WEEK = ['一', '二', '三', '四', '五', '六', '日'];
  const MONTHS = Array.from({ length: 12 }, (_, i) => `${i + 1}月`);

  const pad = (n: number) => String(n).padStart(2, '0');
  const keyOf = (y: number, m: number, d: number) => `${y}-${pad(m + 1)}-${pad(d)}`;
  const daysIn = (y: number, m: number) => new Date(y, m + 1, 0).getDate();
  const inRange = (k: string) => (!min || k >= min) && (!max || k <= max);

  function parseLoose(s: string): string {
    const m = s.trim().match(/^(\d{4})-(\d{1,2})-(\d{1,2})$/);
    if (!m) return '';
    const y = Number(m[1]);
    const mo = Number(m[2]);
    const d = Number(m[3]);
    if (mo < 1 || mo > 12 || d < 1 || d > daysIn(y, mo - 1)) return '';
    return keyOf(y, mo - 1, d);
  }

  function set(v: string) {
    value = v; // text 是 $derived(value)，跟着更新
    onchange?.(v);
  }

  function follow(k: string) {
    const [y, m] = k.split('-').map(Number);
    viewY = y;
    viewM = m - 1;
  }

  function commitText() {
    const v = parseLoose(text);
    if (v) {
      if (v !== value) set(v);
      else text = v; // 顺手补零（2026-1-2 → 2026-01-02）
      follow(v);
    } else {
      text = value; // 不是合法日期就回退，绝不带脏值进表单
    }
  }

  function show() {
    if (open) return;
    const picked = parseLoose(value); // 防御历史脏数据：解析不出就落在今天所在月份
    follow(picked || todayStr());
    cur = picked || todayStr();
    view = 'days';
    // 右侧放不下就右对齐，免得浮层支到屏幕外（弹窗右列触发时）
    if (box) {
      const r = box.getBoundingClientRect();
      flip = r.left + POP_W > window.innerWidth && r.right >= POP_W;
    }
    open = true;
  }

  function hide() {
    open = false;
  }

  function pick(k: string, dim: boolean) {
    set(k);
    if (dim) follow(k); // 点了相邻月的灰日子，视图跟过去
    hide();
  }

  function goToday() {
    set(todayStr());
    follow(value);
    view = 'days';
    cur = value;
    hide();
  }

  function clearAll() {
    set('');
    hide();
  }

  function shiftViewMonth(n: number) {
    const t = new Date(viewY, viewM + n, 1);
    viewY = t.getFullYear();
    viewM = t.getMonth();
  }

  function shiftViewYear(n: number) {
    viewY += n;
  }

  // 键盘移动光标：年并进月里算，日子先钳进当月再平移，溢出交给 Date 归一（跨年/跨月都对）
  function shiftCur(days = 0, months = 0, years = 0) {
    const [y, m, d] = cur.split('-').map(Number);
    const anchor = new Date(y, m - 1 + months + years * 12, 1);
    const clamp = Math.min(d, daysIn(anchor.getFullYear(), anchor.getMonth()));
    const t = new Date(anchor.getFullYear(), anchor.getMonth(), clamp + days);
    cur = keyOf(t.getFullYear(), t.getMonth(), t.getDate());
    follow(cur);
    view = 'days';
  }

  const yearStart = $derived(Math.floor(viewY / 12) * 12);
  const titleText = $derived(
    view === 'days'
      ? `${viewY}年 ${viewM + 1}月`
      : view === 'months'
        ? `${viewY}年`
        : `${yearStart} – ${yearStart + 11}`
  );

  function drillTitle() {
    if (view === 'days') view = 'months';
    else if (view === 'months') view = 'years';
    else view = 'days';
  }

  type Cell = {
    key: string;
    label: number;
    dim: boolean;
    dis: boolean;
    today: boolean;
    sel: boolean;
    cursor: boolean;
  };

  // 42 格 = 6 行 × 7 列，首尾用相邻月的灰日子补齐
  const grid = $derived.by<Cell[]>(() => {
    const dim = daysIn(viewY, viewM);
    const lead = (new Date(viewY, viewM, 1).getDay() + 6) % 7; // 周一首列
    const today = todayStr();
    const cells: Cell[] = [];
    for (let i = 0; i < 42; i++) {
      const dayNum = i - lead + 1;
      const off = dayNum < 1 ? -1 : dayNum > dim ? 1 : 0;
      const label =
        dayNum < 1 ? dayNum + daysIn(viewY, viewM - 1) : dayNum > dim ? dayNum - dim : dayNum;
      const norm = new Date(viewY, viewM + off, label); // Date 归一处理跨年
      const key = keyOf(norm.getFullYear(), norm.getMonth(), norm.getDate());
      cells.push({
        key,
        label,
        dim: off !== 0,
        dis: !inRange(key),
        today: key === today,
        sel: key === value,
        cursor: key === cur
      });
    }
    return cells;
  });

  function onWindowKey(e: KeyboardEvent) {
    if (!open) return;
    if (e.key === 'Escape') {
      hide();
      return;
    }
    const el = document.activeElement;
    if (e.key === 'Enter') {
      // 手打框回车由输入框自己的处理提交；焦点已在面板按钮上时交给原生 click
      if (el === inputEl || (el && panel && panel.contains(el))) return;
      pick(cur, false);
      e.preventDefault();
      return;
    }
    switch (e.key) {
      case 'ArrowLeft':
        shiftCur(-1);
        break;
      case 'ArrowRight':
        shiftCur(1);
        break;
      case 'ArrowUp':
        shiftCur(-7);
        break;
      case 'ArrowDown':
        shiftCur(7);
        break;
      case 'PageUp':
        if (e.shiftKey) shiftCur(0, 0, -1);
        else shiftCur(0, -1);
        break;
      case 'PageDown':
        if (e.shiftKey) shiftCur(0, 0, 1);
        else shiftCur(0, 1);
        break;
      default:
        return;
    }
    e.preventDefault();
  }

  function onDocClick(e: MouseEvent) {
    if (open && wrap && !wrap.contains(e.target as Node)) hide();
  }
  document.addEventListener('mousedown', onDocClick);
  onDestroy(() => {
    document.removeEventListener('mousedown', onDocClick);
  });
</script>

<svelte:window onkeydown={onWindowKey} />

<div class="flex items-center gap-1" bind:this={wrap}>
  <div class="relative min-w-0 flex-1" bind:this={box}>
    <input
      bind:this={inputEl}
      bind:value={text}
      class={compact ? 'q-input q-ico-r !py-2' : 'q-input q-ico-r'}
      {placeholder}
      aria-label={placeholder}
      autocomplete="off"
      inputmode="numeric"
      readonly={coarse}
      onclick={show}
      onblur={commitText}
      onkeydown={(e) => {
        if (e.key === 'Enter') {
          e.preventDefault();
          commitText();
          hide();
        }
      }}
    />
    <CalendarDays size={compact ? 12 : 14} class="q-cal__ico" aria-hidden="true" />
    {#if open}
      <div class="q-cal" class:q-cal--flip={flip} bind:this={panel} tabindex="-1" data-esc-owner>
        <div class="q-cal__head">
          <button
            type="button"
            class="q-cal__nav"
            aria-label={view === 'years' ? '前十二年' : '上一年'}
            onclick={() => shiftViewYear(view === 'years' ? -12 : -1)}
          >
            <ChevronsLeft size={15} />
          </button>
          {#if view === 'days'}
            <button
              type="button"
              class="q-cal__nav"
              aria-label="上个月"
              onclick={() => shiftViewMonth(-1)}
            >
              <ChevronLeft size={15} />
            </button>
          {/if}
          <button type="button" class="q-cal__title" title="点这里选年月" onclick={drillTitle}>
            {titleText}
          </button>
          {#if view === 'days'}
            <button
              type="button"
              class="q-cal__nav"
              aria-label="下个月"
              onclick={() => shiftViewMonth(1)}
            >
              <ChevronRight size={15} />
            </button>
          {/if}
          <button
            type="button"
            class="q-cal__nav"
            aria-label={view === 'years' ? '后十二年' : '下一年'}
            onclick={() => shiftViewYear(view === 'years' ? 12 : 1)}
          >
            <ChevronsRight size={15} />
          </button>
        </div>
        {#if view === 'days'}
          <div class="q-cal__week">
            {#each WEEK as w (w)}<span class="q-cal__wk">{w}</span>{/each}
          </div>
          <div class="q-cal__grid">
            {#each grid as c (c.key)}
              <button
                type="button"
                class="q-cal__day"
                class:q-cal__day--dim={c.dim}
                class:q-cal__day--today={c.today}
                class:q-cal__day--sel={c.sel}
                class:q-cal__day--cur={c.cursor && !c.sel}
                disabled={c.dis}
                aria-label={c.key}
                onclick={() => pick(c.key, c.dim)}
              >
                {c.label}
              </button>
            {/each}
          </div>
        {:else if view === 'months'}
          <div class="q-cal__mgrid">
            {#each MONTHS as m, i (m)}
              <button
                type="button"
                class="q-cal__day"
                class:q-cal__day--sel={value.startsWith(`${viewY}-${pad(i + 1)}`)}
                onclick={() => {
                  viewM = i;
                  view = 'days';
                }}
              >
                {m}
              </button>
            {/each}
          </div>
        {:else}
          <div class="q-cal__mgrid">
            {#each Array.from({ length: 12 }, (_, i) => yearStart + i) as y (y)}
              <button
                type="button"
                class="q-cal__day"
                class:q-cal__day--sel={value.startsWith(`${y}-`)}
                onclick={() => {
                  viewY = y;
                  view = 'months';
                }}
              >
                {y}
              </button>
            {/each}
          </div>
        {/if}
        <div class="q-cal__foot">
          <button type="button" class="q-btn q-btn--ghost q-btn--sm" onclick={goToday}>今天</button>
          {#if clearable}
            <button type="button" class="q-btn q-btn--ghost q-btn--sm" onclick={clearAll}>
              清除
            </button>
          {/if}
        </div>
      </div>
    {/if}
  </div>
  {#if clearable && value}
    <button type="button" class="q-iconbtn !h-7 !w-7 shrink-0" title="清除" onclick={clearAll}>
      <X size={compact ? 12 : 14} />
    </button>
  {/if}
</div>
