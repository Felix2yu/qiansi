<script lang="ts">
  import { onMount, untrack } from 'svelte';
  import { route, replace } from '../lib/router';
  import { urlQuery, urlInt, syncQuery, trackScroll, restoreScroll } from '../lib/listState';
  import {
    API,
    yuan,
    toFen,
    todayLocal,
    KIND_LABEL,
    DIRECTION_LABEL,
    type Event,
    type Transaction,
    type Repayment
  } from '../lib/api';
  import { Plus, Trash2, Wallet } from '@lucide/svelte';
  import Modal from '../lib/ui/Modal.svelte';
  import PageHeader from '../lib/ui/PageHeader.svelte';
  import Empty from '../lib/ui/Empty.svelte';
  import LoadError from '../lib/ui/LoadError.svelte';
  import DatePicker from '../lib/ui/DatePicker.svelte';
  import { personLabel, loadSelf } from '../lib/self.svelte';
  import { dict, ensure } from '../lib/dict.svelte';
  import PersonPicker from '../lib/PersonPicker.svelte';
  import { toast, errText } from '../lib/toast.svelte';
  import { ask } from '../lib/ask.svelte';
  import { RECOVER_NOTE, trashOne } from '../lib/trash';

  let list = $state<Transaction[]>([]);
  // 加载失败与「暂无记录」必须分开显示：前者是没读到，后者是真的没有
  let loadError = $state('');
  const events = $derived(dict.events);
  // 「关联事件」下拉只带最近 100 条往来。编辑一笔关联了更早往来的账目时，
  // 当前关联值必须出现在选项里——否则 select 找不到匹配项会落到空值上，
  // 用户什么都没做，保存却把关联静默改没了。这里把当前关联补进来。
  let extraEvents = $state<Event[]>([]);
  // 按 id 去重：字典异步补齐后，「编辑时单独补拉的那条」可能已在列表里，
  // 重复 key 会让 Svelte 的 each 报错、下拉里同一场往来出现两次
  const eventOptions = $derived.by(() => {
    const seen = new Set<string>();
    const out: Event[] = [];
    for (const e of [...extraEvents, ...events]) {
      if (seen.has(e.id)) continue;
      seen.add(e.id);
      out.push(e);
    }
    return out;
  });
  let showForm = $state(false);
  let editId = $state('');
  let form = $state(emptyForm());
  // 表单是否有未保存改动：关闭弹窗时据此确认
  let formDirty = $state(false);
  let formBaseline = $state('');
  function markFormClean() {
    formBaseline = untrack(() => JSON.stringify(form));
    formDirty = false;
  }
  $effect(() => {
    if (formBaseline) formDirty = JSON.stringify(form) !== formBaseline;
  });
  // 编辑时把账目自带的名字交给选人控件显示，省一次回查
  let pickedName = $state('');
  // 还款面板
  let repayOf = $state<Transaction | null>(null);
  let repayList = $state<Repayment[]>([]);
  let repayAmount = $state('');
  let repayDate = $state(todayLocal());
  let repayNote = $state('');
  // 提交中标志：没有它，连点两下「登记」会生成两条相同还款
  let repaySaving = $state(false);
  const repayWord = $derived(repayOf?.direction === 'out' ? '收款' : '还款');

  function emptyForm() {
    return {
      person_id: '',
      kind: 'loan',
      direction: 'out',
      amount_yuan: '',
      title: '',
      occurred_at: todayLocal(),
      due_date: '',
      event_id: '',
      settled: false,
      settled_at: ''
    };
  }

  const PAGE = 50;
  let page = $state(0);
  let hasMore = $state(false);

  // 账目以前只能整张表往下翻：想「只看还没收回来的」得自己一行行数。
  let filterPerson = $state('');
  let filterKind = $state('');
  let filterSettled = $state('');
  let filterFrom = $state('');
  let filterTo = $state('');
  const anyFilter = $derived(
    !!(filterPerson || filterKind || filterSettled || filterFrom || filterTo)
  );

  function clearFilters() {
    filterPerson = '';
    filterKind = '';
    filterSettled = '';
    filterFrom = '';
    filterTo = '';
    void load();
  }

  // 同往来页：连着改两个筛选项时只认最新一趟请求的结果
  let reqId = 0;
  let loading = $state(false);

  async function load(reset = true) {
    if (reset) page = 0;
    const mine = ++reqId;
    loading = true;
    const qs = new URLSearchParams({ limit: String(PAGE), offset: String(page * PAGE) });
    if (filterPerson) qs.set('person_id', filterPerson);
    if (filterKind) qs.set('kind', filterKind);
    if (filterSettled) qs.set('settled', filterSettled);
    if (filterFrom) qs.set('from', filterFrom);
    if (filterTo) qs.set('to', filterTo);
    let batch: Transaction[];
    try {
      batch = await API.get<Transaction[]>(`/api/v1/transactions?${qs}`);
    } catch (err) {
      if (mine === reqId) {
        loadError = errText(err);
        toast.fail('加载失败', err);
        loading = false;
      }
      return;
    }
    if (mine !== reqId) return;
    loading = false;
    loadError = '';
    hasMore = batch.length === PAGE;
    list = reset ? batch : [...list, ...batch];
  }
  async function loadMore() {
    const prev = page;
    page += 1;
    await load(false);
    // 失败时页码已自增，直接再点会跳过一整页且无提示；退回失败前的位置
    if (loadError) page = prev;
  }

  // ===== 列表状态续接：筛选进 URL、滚动位置进 sessionStorage =====
  let ready = $state(false);

  function readFilters() {
    filterPerson = urlQuery('person');
    filterKind = urlQuery('kind');
    filterSettled = urlQuery('settled');
    filterFrom = urlQuery('from');
    filterTo = urlQuery('to');
  }

  async function loadInitial() {
    // 先取 p：load() 会把 page 归零，随后的 URL 同步又会把 p 从地址栏抹掉
    const savedPage = urlInt('p');
    await load();
    for (let i = 1; i <= savedPage && hasMore && !loadError; i++) {
      page = i;
      await load(false);
    }
  }

  // 先消费一次性 ?focus（全局搜索点进来的那条账目），再回写筛选，避免互相冲掉
  $effect(() => {
    if (!ready) return;
    if (location.pathname !== '/money') return;
    const focusId = $route.query.focus;
    if (focusId) {
      void openEditById(focusId);
      replace('/money');
      return;
    }
    syncQuery('/money', {
      person: filterPerson,
      kind: filterKind,
      settled: filterSettled,
      from: filterFrom,
      to: filterTo,
      p: page || ''
    });
  });

  onMount(() => {
    const stopScroll = trackScroll();
    loadSelf();
    ensure('events');
    readFilters();
    ready = true;
    void (async () => {
      await loadInitial();
      if (!$route.query.focus) restoreScroll();
    })();
    return stopScroll;
  });

  function openCreate() {
    editId = '';
    form = emptyForm();
    pickedName = '';
    markFormClean();
    showForm = true;
  }

  // 详情灌入表单（编辑与搜索深链共用）
  async function fillEdit(full: Transaction) {
    editId = full.id;
    pickedName = full.person_name || '';
    // 当前关联的往来若不在「最近 100 条」里，单独取回来补进选项，
    // 保证保存时不会把旧关联静默清空
    if (full.event_id && !dict.events.some((e) => e.id === full.event_id)) {
      try {
        const ev = (await API.get(`/api/v1/events/${full.event_id}`)) as Event;
        extraEvents = [ev, ...extraEvents.filter((e) => e.id !== ev.id)];
      } catch {
        // 事件已不存在：选项里没有它，保存即解除关联，与后端口径一致
      }
    }
    form = {
      person_id: full.person_id,
      kind: full.kind,
      direction: full.direction,
      amount_yuan: yuan(full.amount_fen),
      title: full.title || '',
      occurred_at: (full.occurred_at || '').slice(0, 10),
      due_date: full.due_date ? full.due_date.slice(0, 10) : '',
      event_id: full.event_id || '',
      settled: !!full.settled,
      // PUT 整行覆盖：不回传的话，还款自动结清时写入的时间戳会被抹掉
      settled_at: full.settled_at || ''
    };
    markFormClean();
    showForm = true;
  }

  async function openEdit(t: Transaction) {
    try {
      const full = (await API.get(`/api/v1/transactions/${t.id}`)) as Transaction;
      await fillEdit(full);
    } catch (err) {
      toast.fail('读取账目失败', err);
    }
  }

  async function openEditById(id: string) {
    try {
      const full = (await API.get(`/api/v1/transactions/${id}`)) as Transaction;
      await fillEdit(full);
    } catch (err) {
      toast.fail('读取账目失败', err);
    }
  }

  function closeForm() {
    showForm = false;
    editId = '';
    formDirty = false;
  }

  let saving = $state(false);
  async function submit() {
    if (saving) return;
    const fen = toFen(form.amount_yuan);
    if (!form.person_id || fen <= 0) {
      toast.error('请选择联系人并填写大于 0 的金额（元）');
      return;
    }
    // 只有借还才有「未结清」：礼物/花销提交即了结，避免被算进欠账口径
    const body: any = {
      person_id: form.person_id,
      kind: form.kind,
      direction: form.direction,
      amount_fen: fen,
      title: form.title,
      occurred_at: form.occurred_at || todayLocal(),
      due_date: form.due_date || '',
      event_id: form.event_id || '',
      settled: form.kind === 'loan' ? !!form.settled : true,
      settled_at: form.settled_at || ''
    };
    const isEdit = !!editId;
    saving = true;
    try {
      if (isEdit) await API.put(`/api/v1/transactions/${editId}`, body);
      else await API.post('/api/v1/transactions', body);
    } catch (err) {
      toast.fail('保存失败', err);
      return;
    } finally {
      saving = false;
    }
    closeForm();
    toast.ok(isEdit ? '已更新' : '已记一笔');
    await load();
  }

  async function remove(id: string) {
    if (
      !(await ask({
        title: '删除这笔记录？',
        detail: '这笔账目连同它的还款登记一起进回收站，' + RECOVER_NOTE,
        danger: true,
        confirmLabel: '删除'
      }))
    )
      return;
    await trashOne('transaction', id, load, '已删除');
  }

  // 名字随账目一起回来，不再为了这几个字拉全量名单
  function who(t: { person_id: string; person_name?: string }) {
    return personLabel({ id: t.person_id, name: t.person_name || '（已删除）' });
  }
  function remaining(t: Transaction) {
    return Math.max(0, t.amount_fen - (t.repaid_fen || 0));
  }

  async function refreshRepay() {
    if (!repayOf) return;
    repayList = (await API.get(`/api/v1/transactions/${repayOf.id}/repayments`)) as Repayment[];
    repayOf = (await API.get(`/api/v1/transactions/${repayOf.id}`)) as Transaction;
  }

  async function openRepay(t: Transaction) {
    repayOf = t;
    repayAmount = '';
    repayDate = todayLocal();
    repayNote = '';
    try {
      await refreshRepay();
    } catch (err) {
      toast.fail('读取还款记录失败', err);
    }
  }

  async function submitRepay() {
    if (!repayOf || repaySaving) return;
    const fen = toFen(repayAmount);
    if (fen <= 0) {
      toast.error(`请填写${repayWord}金额（元）`);
      return;
    }
    const txId = repayOf.id;
    repaySaving = true;
    try {
      await API.post(`/api/v1/transactions/${txId}/repayments`, {
        amount_fen: fen,
        occurred_at: repayDate || todayLocal(),
        note: repayNote
      });
      // 还清则自动标记为结清
      const fresh = (await API.get(`/api/v1/transactions/${txId}`)) as Transaction;
      if (remaining(fresh) === 0 && !fresh.settled) {
        await API.put(`/api/v1/transactions/${fresh.id}`, { ...fresh, settled: true });
      }
      repayAmount = '';
      repayNote = '';
      await load();
      await refreshRepay();
      toast.ok(`已登记${repayWord}`);
    } catch (err) {
      toast.fail(`${repayWord}登记失败`, err);
      await refreshRepay().catch(() => {});
    } finally {
      repaySaving = false;
    }
  }

  // 一键填入剩余待还，避免手算（也避免多还一位小数被后端拦回）
  function fillRemaining() {
    if (!repayOf) return;
    repayAmount = yuan(remaining(repayOf));
  }

  async function removeRepay(id: string) {
    if (!repayOf) return;
    if (
      !(await ask({
        title: '删除这条还款记录？',
        detail: '删除后这笔借还的已还金额会回退。',
        danger: true,
        confirmLabel: '删除'
      }))
    )
      return;
    try {
      await API.delete(`/api/v1/transactions/${repayOf.id}/repayments/${id}`);
      await load();
      await refreshRepay();
      toast.ok('已删除');
    } catch (err) {
      toast.fail('删除失败', err);
    }
  }
  // 只翻转结清标记（用于「剩下的不用还了」这类场景，不生成还款流水）
  async function toggleSettled(t: Transaction) {
    if (!t.settled && remaining(t) > 0) {
      const ok = await ask({
        title: '标记为无需归还？',
        detail: `这笔还有 ¥${yuan(remaining(t))} 未还。标记结清只关闭欠款提示，不会生成还款流水；对方之后真还了，可以再登记一笔还款记录。`,
        confirmLabel: '标记结清',
        cancelLabel: '再想想'
      });
      if (!ok) return;
    }
    try {
      const fresh = (await API.get(`/api/v1/transactions/${t.id}`)) as Transaction;
      const settled = !fresh.settled;
      await API.put(`/api/v1/transactions/${t.id}`, { ...fresh, settled });
      // 翻回去就是撤销，不必再点一次
      toast.undoable(settled ? '已标记结清' : '已取消结清', async () => {
        await API.put(`/api/v1/transactions/${t.id}`, { ...fresh, settled: !settled }).catch(
          () => {}
        );
        await load();
      });
      await load();
    } catch (err) {
      toast.fail('操作失败', err);
    }
  }
</script>

<div class="q-page">
  <PageHeader title="金钱往来" subtitle="借款、还款、礼物、花销">
    {#snippet actions()}
      <button class="q-btn q-btn--primary q-btn--sm" onclick={openCreate}>
        <Plus size={14} /> 新建
      </button>
    {/snippet}
  </PageHeader>

  <div class="q-stack">
    <!-- 筛选工具条 -->
    <div class="q-card q-card--tight flex flex-wrap items-center gap-2">
      <div class="w-48">
        <PersonPicker
          bind:value={filterPerson}
          placeholder="全部联系人"
          compact={true}
          onchange={() => load()}
        />
      </div>
      <select
        bind:value={filterKind}
        onchange={() => load()}
        aria-label="按类别筛选"
        class="q-select q-select--auto !py-2"
      >
        <option value="">全部类别</option>
        <option value="loan">借还</option>
        <option value="gift">礼物</option>
        <option value="expense">花销</option>
        <option value="other">其它</option>
      </select>
      <select
        bind:value={filterSettled}
        onchange={() => load()}
        aria-label="按结清状态筛选"
        class="q-select q-select--auto !py-2"
      >
        <option value="">结清与否</option>
        <option value="0">未结清</option>
        <option value="1">已结清</option>
      </select>
      <!-- 窄屏整组独占一行并允许换行：两个 w-40 会把 320px 屏撑出横向滚动 -->
      <div class="flex w-full flex-wrap items-center gap-1.5 sm:w-auto sm:flex-nowrap">
        <div class="w-36 sm:w-40">
          <DatePicker
            bind:value={filterFrom}
            onchange={() => load()}
            compact
            placeholder="起始日期"
          />
        </div>
        <span class="text-xs" style="color: var(--q-muted);">至</span>
        <div class="w-36 sm:w-40">
          <DatePicker
            bind:value={filterTo}
            onchange={() => load()}
            compact
            placeholder="截止日期"
          />
        </div>
      </div>
      {#if anyFilter}
        <button class="q-btn q-btn--ghost q-btn--sm" onclick={clearFilters}>清除筛选</button>
      {/if}
    </div>

    <div class="q-stack--tight flex flex-col">
      {#each list as t (t.id)}
        {@const out = t.direction === 'out'}
        <div class="q-row">
          <div
            class="q-avatar h-10 w-10 text-sm"
            style={`background: color-mix(in srgb, ${out ? 'var(--q-c-money)' : 'var(--q-ok)'} 16%, var(--q-surface)); color: ${out ? 'var(--q-c-money)' : 'var(--q-ok)'};`}
          >
            {out ? '出' : '入'}
          </div>
          <div class="min-w-0 flex-1">
            <div class="truncate text-sm font-medium">
              {who(t)}{t.title && ` · ${t.title}`}
            </div>
            <!-- 不加 truncate：还款/待还与日期在窄屏要能换行显示，而不是被省略号吃掉 -->
            <div class="q-num mt-0.5 text-xs" style="color: var(--q-muted);">
              <span class="q-money">¥{yuan(t.amount_fen)}</span> · {KIND_LABEL[t.kind] || t.kind} ·
              {DIRECTION_LABEL[t.direction] || t.direction} ·
              {new Date(t.occurred_at).toLocaleDateString()}
              {#if t.kind === 'loan'}
                {t.settled ? ' · 已结清' : ''}
                {#if !t.settled && (t.repaid_fen || 0) > 0}
                  · 已还 <span class="q-money">¥{yuan(t.repaid_fen || 0)}</span>，待还
                  <span class="q-money">¥{yuan(remaining(t))}</span>
                {/if}
              {/if}
              {t.event_title && ` · 关联事件：${t.event_title}`}
            </div>
          </div>
          <div
            class="q-num q-money shrink-0 text-sm font-semibold"
            style={`color: ${out ? 'var(--q-c-money)' : 'var(--q-ok)'};`}
          >
            {out ? '-' : '+'}¥{yuan(t.amount_fen)}
          </div>
          <div class="flex shrink-0 items-center gap-1">
            {#if t.kind === 'loan'}
              <button class="q-btn q-btn--ghost q-btn--sm" onclick={() => openRepay(t)}>
                {out ? '收款' : '还款'}
              </button>
              <button class="q-btn q-btn--ghost q-btn--sm" onclick={() => toggleSettled(t)}>
                {t.settled ? '取消结清' : remaining(t) > 0 ? '无需归还' : '结清'}
              </button>
            {/if}
            <button class="q-btn q-btn--ghost q-btn--sm" onclick={() => openEdit(t)}>编辑</button>
            <button class="q-iconbtn !h-8 !w-8" onclick={() => remove(t.id)} title="删除">
              <Trash2 size={14} />
            </button>
          </div>
        </div>
      {:else}
        {#if loadError}
          <LoadError text={`加载失败：${loadError}`} onretry={() => load()} />
        {:else if loading && list.length === 0}
          <div class="py-12 text-center text-sm" style="color: var(--q-muted);">加载中…</div>
        {:else}
          <Empty
            icon={Wallet}
            text={anyFilter ? '没有符合条件的记录' : '暂无记录，记一笔借还或礼物'}
          />
        {/if}
      {/each}
    </div>

    {#if loadError && list.length > 0}
      <div class="text-center text-sm" style="color: var(--q-danger);">
        加载失败：{loadError}
        <button class="q-btn q-btn--ghost q-btn--sm" onclick={() => load()}>重试</button>
      </div>
    {/if}

    {#if hasMore}
      <div class="text-center">
        <button class="q-btn q-btn--ghost" onclick={loadMore}>
          加载更多（已显示 {list.length} 条）
        </button>
      </div>
    {/if}
  </div>
</div>

{#if showForm}
  <Modal wide dirty={formDirty} onclose={closeForm} title={editId ? '编辑账目' : '新建账目'}>
    <div class="q-stack--tight flex flex-col">
      <PersonPicker
        bind:value={form.person_id}
        selectedName={pickedName}
        placeholder="选择联系人"
        clearable={false}
      />
      <div class="grid grid-cols-2 gap-2">
        <select bind:value={form.kind} class="q-select">
          <option value="loan">借还</option>
          <option value="gift">礼物</option>
          <option value="expense">花销</option>
          <option value="other">其它</option>
        </select>
        <select bind:value={form.direction} class="q-select">
          <option value="out">我支出</option>
          <option value="in">我收入</option>
        </select>
      </div>
      <input
        type="number"
        step="0.01"
        min="0"
        bind:value={form.amount_yuan}
        class="q-input"
        placeholder="金额（元）"
      />
      <input bind:value={form.title} class="q-input" placeholder="标题（如：生日礼物）" />
      <div class="grid grid-cols-2 gap-2">
        <DatePicker bind:value={form.occurred_at} />
        <DatePicker bind:value={form.due_date} placeholder="到期（可选）" />
      </div>
      <select bind:value={form.event_id} class="q-select">
        <option value="">关联事件（可选）</option>
        {#each eventOptions as e (e.id)}
          <option value={e.id}>{new Date(e.event_date).toLocaleDateString()} · {e.title}</option>
        {/each}
      </select>
      {#if form.kind === 'loan'}
        <label
          class="flex cursor-pointer items-center gap-2 text-sm select-none"
          style="color: var(--q-muted);"
        >
          <input type="checkbox" bind:checked={form.settled} /> 已结清
        </label>
      {:else}
        <p class="q-hint !mt-0">礼物/花销提交即视为了结，不计入未还金额</p>
      {/if}
    </div>
    {#snippet foot()}
      <button class="q-btn q-btn--ghost" onclick={closeForm}>取消</button>
      <button class="q-btn q-btn--primary" onclick={submit} disabled={saving}>保存</button>
    {/snippet}
  </Modal>
{/if}

{#if repayOf}
  <Modal wide onclose={() => (repayOf = null)} title={`${repayWord}流水 · ${who(repayOf)}`}>
    <div class="q-stack">
      <div class="q-well q-num text-sm" style="color: var(--q-muted);">
        本金 <span class="q-money">¥{yuan(repayOf.amount_fen)}</span> · 已{repayWord}
        <span class="q-money">¥{yuan(repayOf.repaid_fen || 0)}</span> · 待{repayWord}
        <span class="q-money font-semibold" style="color: var(--q-text);">
          ¥{yuan(remaining(repayOf))}
        </span>
      </div>
      <ul class="q-stack--tight flex max-h-48 flex-col overflow-auto">
        {#each repayList as r (r.id)}
          <li class="q-row !py-2 text-sm">
            <span class="q-num q-money">¥{yuan(r.amount_fen)}</span>
            <span class="q-num" style="color: var(--q-muted);">
              {r.occurred_at}{r.note ? ` · ${r.note}` : ''}
            </span>
            <button
              class="q-iconbtn ml-auto !h-7 !w-7"
              onclick={() => removeRepay(r.id)}
              title="删除"
            >
              <Trash2 size={13} />
            </button>
          </li>
        {:else}
          <li class="py-1 text-sm" style="color: var(--q-muted);">还没有{repayWord}记录</li>
        {/each}
      </ul>
      <div class="grid grid-cols-3 gap-2">
        <input
          type="number"
          step="0.01"
          min="0"
          bind:value={repayAmount}
          placeholder={`本次${repayWord}（元）`}
          class="q-input"
        />
        <DatePicker bind:value={repayDate} />
        <input bind:value={repayNote} placeholder="备注（可选）" class="q-input" />
      </div>
      {#if remaining(repayOf) > 0}
        <div>
          <button class="link-btn" onclick={fillRemaining}>
            填入剩余 ¥{yuan(remaining(repayOf))}，一次{repayWord === '收款' ? '收' : '还'}清
          </button>
        </div>
      {/if}
    </div>
    {#snippet foot()}
      <button class="q-btn q-btn--ghost" onclick={() => (repayOf = null)}>关闭</button>
      <button class="q-btn q-btn--primary" onclick={submitRepay} disabled={repaySaving}>
        {repaySaving ? '登记中…' : `登记${repayWord}`}
      </button>
    {/snippet}
  </Modal>
{/if}
