<script lang="ts">
  import { askBox, answerAsk } from './ask.svelte';

  // 确认框宿主：挂在 App 上，全站共用一个。
  // 交互契约与 web-presets/svelte ConfirmDialog 对齐：Esc/遮罩=取消、Tab 焦点陷阱、
  // 打开时锁滚动；本仓产品选择是「所有确认都把初始焦点放在取消」（比标准件更严，保留）。
  let panel = $state<HTMLDivElement | undefined>(undefined);
  let cancelBtn = $state<HTMLButtonElement | undefined>(undefined);
  const a = $derived(askBox.pending);

  const FOCUSABLE =
    'button:not([disabled]),[href],input:not([disabled]),select:not([disabled]),textarea:not([disabled]),[tabindex]:not([tabindex="-1"])';

  function onKeydown(e: KeyboardEvent) {
    if (!askBox.pending) return;
    if (e.key === 'Escape') {
      // 捕获阶段截断：底下可能还挂着脏表单 Modal，它的 Esc 逻辑必须让给确认框
      e.stopPropagation();
      answerAsk(false);
      return;
    }
    if (e.key !== 'Tab' || !panel) return;
    const items = [...panel.querySelectorAll<HTMLElement>(FOCUSABLE)].filter(
      (el) => el.offsetParent !== null
    );
    if (items.length === 0) return;
    const first = items[0];
    const last = items[items.length - 1];
    const active = document.activeElement as HTMLElement | null;
    // 焦点不在面板内时（含刚打开落在 body），Tab 直接牵回面板
    if (!panel.contains(active)) {
      e.preventDefault();
      (e.shiftKey ? last : first).focus();
      return;
    }
    if (e.shiftKey && active === first) {
      e.preventDefault();
      last.focus();
    } else if (!e.shiftKey && active === last) {
      e.preventDefault();
      first.focus();
    }
  }

  // pending 一出现就安置焦点、锁背景滚动并挂捕获键盘监听；消失时全部还原
  $effect(() => {
    if (!a) return;
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';
    const raf = requestAnimationFrame(() => cancelBtn?.focus());
    window.addEventListener('keydown', onKeydown, true);
    return () => {
      cancelAnimationFrame(raf);
      document.body.style.overflow = prevOverflow;
      window.removeEventListener('keydown', onKeydown, true);
    };
  });
</script>

{#if a}
  <div class="q-modal z-[70]" role="alertdialog" aria-modal="true" aria-label={a.title}>
    <button
      type="button"
      aria-label="关闭确认框"
      class="q-modal__veil"
      onclick={() => answerAsk(false)}
    ></button>
    <div class="q-modal__panel" role="document" bind:this={panel} tabindex="-1">
      <div class="q-modal__body !pt-9">
        <h2 class="q-modal__title mb-2" style={a.danger ? 'color: var(--q-danger);' : ''}>
          {a.title}
        </h2>
        {#if a.detail}
          <p class="text-sm leading-relaxed" style="color: var(--q-muted);">{a.detail}</p>
        {/if}
        <div class="mt-5 flex justify-end gap-2">
          <button
            type="button"
            bind:this={cancelBtn}
            class="q-btn q-btn--ghost"
            onclick={() => answerAsk(false)}
          >
            {a.cancelLabel || '取消'}
          </button>
          <button
            type="button"
            class="q-btn"
            class:q-btn--danger={a.danger}
            class:q-btn--primary={!a.danger}
            onclick={() => answerAsk(true)}
          >
            {a.confirmLabel || '确定'}
          </button>
        </div>
      </div>
    </div>
  </div>
{/if}
