<script lang="ts">
  import { onDestroy } from 'svelte';
  import { Clock, X } from '@lucide/svelte';

  // 时间选择控件：替换原生 type="time"（HH:MM）。触发器是纯按钮，点开时/分网格。
  // 浮层范式与 DatePicker / PersonPicker 一致：data-esc-owner + 外点关闭。
  let {
    value = $bindable(''),
    placeholder = '选择时间',
    clearable = false,
    compact = false,
    onchange
  }: {
    value?: string;
    placeholder?: string;
    clearable?: boolean;
    compact?: boolean;
    onchange?: (v: string) => void;
  } = $props();

  let open = $state(false);
  let wrap: HTMLDivElement | undefined = $state();

  const pad = (n: number) => String(n).padStart(2, '0');
  const HOURS = Array.from({ length: 24 }, (_, i) => pad(i));
  // 备份计划以分钟排程，5 分钟一档够用且格子数量可控
  const MINUTES = Array.from({ length: 12 }, (_, i) => pad(i * 5));

  const hour = $derived(value ? value.slice(0, 2) : '');
  const minute = $derived(value ? value.slice(3, 5) : '');

  function set(v: string) {
    value = v;
    onchange?.(v);
  }

  function show() {
    open = true;
  }

  function hide() {
    open = false;
  }

  function pickHour(h: string) {
    set(`${h}:${minute || '00'}`); // 保留已选的分，空则默认整点
  }

  function pickMinute(m: string) {
    set(`${hour || '00'}:${m}`);
    hide(); // 分落定即完成，顺手收起
  }

  function pickNow() {
    const d = new Date();
    set(`${pad(d.getHours())}:${pad(d.getMinutes())}`);
    hide();
  }

  function clearAll() {
    set('');
    hide();
  }

  function onWindowKey(e: KeyboardEvent) {
    if (open && e.key === 'Escape') hide();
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

<div class="relative flex items-center gap-1" bind:this={wrap}>
  <button
    type="button"
    class={compact ? 'q-input !py-1.5 !text-xs' : 'q-input'}
    style="cursor: pointer; text-align: left;"
    aria-label={value || placeholder}
    onclick={show}
  >
    <span class="flex items-center justify-between gap-2">
      <span class={value ? 'truncate' : 'truncate !text-[var(--q-faint)]'}>
        {value || placeholder}
      </span>
      <Clock size={compact ? 12 : 14} class="shrink-0 opacity-60" />
    </span>
  </button>
  {#if clearable && value}
    <button type="button" class="q-iconbtn !h-7 !w-7 shrink-0" title="清除" onclick={clearAll}>
      <X size={compact ? 12 : 14} />
    </button>
  {/if}
  {#if open}
    <div class="q-time" data-esc-owner>
      <div class="q-time__cap">时</div>
      <div class="q-time__grid">
        {#each HOURS as h (h)}
          <button
            type="button"
            class="q-time__cell"
            class:q-time__cell--sel={hour === h}
            onclick={() => pickHour(h)}
          >
            {h}
          </button>
        {/each}
      </div>
      <div class="q-time__cap">分</div>
      <div class="q-time__grid">
        {#each MINUTES as m (m)}
          <button
            type="button"
            class="q-time__cell"
            class:q-time__cell--sel={minute === m}
            onclick={() => pickMinute(m)}
          >
            {m}
          </button>
        {/each}
      </div>
      <div class="q-time__foot">
        <button type="button" class="q-btn q-btn--ghost q-btn--sm" onclick={pickNow}>现在</button>
        {#if clearable}
          <button type="button" class="q-btn q-btn--ghost q-btn--sm" onclick={clearAll}>
            清除
          </button>
        {/if}
      </div>
    </div>
  {/if}
</div>
