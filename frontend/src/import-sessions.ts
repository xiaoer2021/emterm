import type { ImportCandidate, ImportScanResult } from './api';
import { api } from './api';
import { clear, h } from './dom';
import { openModal, toast, type ModalHandle } from './modal';

export interface ImportSessionsDialogOptions {
  /** 导入成功后刷新侧栏会话列表 */
  onImported?: () => Promise<void> | void;
}

const STATUS_LABEL: Record<string, string> = {
  exists: '已存在',
  duplicate: '重复',
  unsupported: '不支持',
};

function errText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

/**
 * 导入会话弹窗：自动扫描 iShellPro / Xshell / MobaXterm / OpenSSH / SecureCRT，
 * 也可以手动指定文件或文件夹。只读源客户端；iShellPro / Xshell / MobaXterm / SecureCRT
 * 本机保存的密码自动解密带入（设了主密码/配置口令等解不开时退回不带密码并在备注提示），同一会话自动跳过。
 */
export function importSessionsDialog(opts: ImportSessionsDialogOptions = {}): Promise<void> {
  return new Promise((resolve) => {
    let handle: ModalHandle;
    let candidates: ImportCandidate[] = [];
    let selected = new Set<string>();
    const manualPaths: string[] = [];
    let loading = false;
    let importing = false;
    let closed = false;

    const statusEl = h('div', { class: 'import-status' });
    const warningsEl = h('div', { class: 'import-warnings hidden' });
    const listEl = h('div', { class: 'import-list' });

    const pathInput = h('input', {
      class: 'input',
      type: 'text',
      placeholder: '手动输入文件或文件夹路径（例如 C:\\Users\\你\\.ssh\\config），再点「扫描」',
      autocomplete: 'off',
      onkeydown: (e: Event) => {
        if ((e as KeyboardEvent).key === 'Enter') {
          e.preventDefault();
          void addManualPath(pathInput.value);
        }
      },
    }) as HTMLInputElement;

    const scanBtn = h('button', {
      class: 'btn',
      title: '扫描输入框里的路径',
      onclick: () => void addManualPath(pathInput.value),
    }, '扫描');

    const fileBtn = h('button', {
      class: 'btn',
      title: '选择文件：ishellpro.db、.xsh、MobaXterm.ini、.mxtsessions、.ssh/config、SecureCRT .ini',
      onclick: () => void browseFile(),
    }, '选择文件…');

    const dirBtn = h('button', {
      class: 'btn',
      title: '选择文件夹：例如 Xshell 的 Sessions 目录',
      onclick: () => void browseDir(),
    }, '选择文件夹…');

    const importBtn = h('button', {
      class: 'btn primary',
      disabled: true,
      onclick: () => void doImport(),
    }, '导入所选') as HTMLButtonElement;

    const cancelBtn = h('button', {
      class: 'btn',
      onclick: () => handle.close(),
    }, '取消');

    const body = h('div', { class: 'import-dialog' }, [
      h('div', { class: 'import-tip' }, [
        h('strong', null, '从其它 SSH 客户端导入会话'),
        h('span', null, '只读扫描，不会修改源客户端的数据；iShellPro、Xshell、MobaXterm、SecureCRT 本机保存的登录密码（及 iShellPro 的私钥口令）会自动解码带入，导入后可直接连接；源客户端设了主密码/配置口令、换了电脑或当前 Windows 用户不是保存密码的用户时，会照常导入但不带密码并在备注里提示。导入的会话默认放到「未分组」，同一用户、主机、端口已存在或重复的会自动跳过。'),
      ]),
      h('div', { class: 'import-toolbar' }, [pathInput, scanBtn, fileBtn, dirBtn]),
      statusEl,
      warningsEl,
      listEl,
    ]);

    function setBusy(): void {
      const busy = loading || importing;
      scanBtn.disabled = busy;
      fileBtn.disabled = busy;
      dirBtn.disabled = busy;
      pathInput.disabled = busy;
      updateFooter();
    }

    function selectedNew(): ImportCandidate[] {
      return candidates.filter((c) => selected.has(c.key) && c.status === 'new');
    }

    function updateFooter(): void {
      const n = selectedNew().length;
      importBtn.disabled = loading || importing || n === 0;
      importBtn.textContent = importing ? '导入中…' : n > 0 ? `导入所选（${n}）` : '导入所选';
    }

    function applyResult(res: ImportScanResult): void {
      candidates = res.candidates ?? [];
      selected = new Set(candidates.filter((c) => c.status === 'new').map((c) => c.key));
      renderStatus(res);
      renderWarnings(res.warnings ?? []);
      renderList();
      updateFooter();
    }

    function renderStatus(res: ImportScanResult): void {
      const total = candidates.length;
      const count = (st: string): number => candidates.filter((c) => c.status === st).length;
      const parts: string[] = [`已扫描 ${res.scanned?.length ?? 0} 个来源`];
      if (total === 0) {
        parts.push('没有找到可导入的 SSH 会话');
      } else {
        parts.push(`共 ${total} 条`, `可导入 ${count('new')} 条`);
        if (count('exists')) parts.push(`已存在 ${count('exists')} 条`);
        if (count('duplicate')) parts.push(`重复 ${count('duplicate')} 条`);
        if (count('unsupported')) parts.push(`不支持 ${count('unsupported')} 条`);
      }
      statusEl.textContent = parts.join(' · ');
    }

    function renderWarnings(list: string[]): void {
      clear(warningsEl);
      if (list.length === 0) {
        warningsEl.classList.add('hidden');
        return;
      }
      warningsEl.classList.remove('hidden');
      for (const w of list) {
        warningsEl.append(h('div', { class: 'import-warn-line' }, w));
      }
    }

    function renderList(): void {
      clear(listEl);
      if (loading && candidates.length === 0) {
        listEl.append(h('div', { class: 'import-empty' }, '正在扫描本机客户端…'));
        return;
      }
      if (candidates.length === 0) {
        listEl.append(h('div', { class: 'import-empty' }, [
          h('div', null, '没有扫描到可导入的会话。'),
          h('div', { class: 'import-empty-sub' }, '可以点上面「选择文件…」或「选择文件夹…」手动指定。自动扫描支持 iShellPro（ishellpro.db）、Xshell（.xsh）、MobaXterm（MobaXterm.ini / .mxtsessions）、OpenSSH（~/.ssh/config）和 SecureCRT（Sessions/*.ini）。'),
        ]));
        return;
      }

      const groups = new Map<string, { label: string; path: string; items: ImportCandidate[] }>();
      for (const c of candidates) {
        const gk = `${c.source}|${c.sourcePath}`;
        if (!groups.has(gk)) {
          groups.set(gk, { label: c.sourceLabel || c.source, path: c.sourcePath, items: [] });
        }
        groups.get(gk)!.items.push(c);
      }

      for (const g of groups.values()) {
        const selectable = g.items.filter((c) => c.status === 'new').length;
        const head = h('div', { class: 'import-group-head' }, [
          h('span', { class: 'import-src' }, g.label),
          h('span', { class: 'import-src-path', title: g.path }, g.path),
          h('span', { class: 'import-src-count' }, selectable > 0 ? `${selectable} 条可导入 / 共 ${g.items.length} 条` : `共 ${g.items.length} 条`),
        ]);
        const rows = h('div', { class: 'import-rows' });
        for (const c of g.items) rows.append(renderRow(c));
        listEl.append(h('div', { class: 'import-group' }, [head, rows]));
      }
    }

    function renderRow(c: ImportCandidate): HTMLElement {
      const ok = c.status === 'new';
      const chk = h('input', { type: 'checkbox' }) as HTMLInputElement;
      chk.className = 'import-chk';
      chk.checked = selected.has(c.key);
      chk.disabled = !ok || loading || importing;
      chk.addEventListener('change', () => {
        if (chk.checked) selected.add(c.key);
        else selected.delete(c.key);
        row.classList.toggle('selected', chk.checked);
        updateFooter();
      });

      const line = h('div', { class: 'import-row-line' }, [
        h('span', { class: 'import-row-name' }, c.name),
        ok ? null : h('span', { class: `import-badge ${c.status}` }, STATUS_LABEL[c.status] ?? '跳过'),
        c.auth === 'key' ? h('span', { class: 'import-badge key' }, '密钥') : null,
      ]);
      const row = h('label', {
        class: `import-row${ok ? '' : ' disabled'}${selected.has(c.key) ? ' selected' : ''}`,
        title: c.note || `${c.user}@${c.host}:${c.port}`,
      }, [
        chk,
        h('div', { class: 'import-row-body' }, [
          line,
          h('div', { class: 'import-row-sub' }, `${c.user}@${c.host}:${c.port}`),
          c.note ? h('div', { class: 'import-row-note' }, c.note) : null,
        ]),
      ]);
      return row;
    }

    /** 重新扫描：自动来源 + 已确认的手动路径。失败时保留原列表并返回错误。 */
    async function rescan(paths: string[]): Promise<{ ok: boolean; error?: string }> {
      if (loading || importing) return { ok: false, error: '正在处理，请稍候' };
      loading = true;
      setBusy();
      if (candidates.length === 0) renderList();
      renderWarnings([]);
      statusEl.textContent = '正在扫描…';
      try {
        const res = await api.scanImports({ auto: true, paths });
        for (const p of paths) {
          if (!manualPaths.includes(p)) manualPaths.push(p);
        }
        // 先结束 loading 再渲染，否则复选框会被写成 disabled 且之后不会重渲染
        loading = false;
        applyResult(res);
        // 扫描结果里已经全部是 exists 时提示一下，免得以为没反应
        return { ok: true };
      } catch (e) {
        const msg = errText(e);
        renderStatusFromCandidates();
        return { ok: false, error: msg };
      } finally {
        loading = false;
        setBusy();
      }
    }

    /** 扫描失败后恢复状态栏文字（列表保持原样） */
    function renderStatusFromCandidates(): void {
      const total = candidates.length;
      const okN = candidates.filter((c) => c.status === 'new').length;
      statusEl.textContent = total === 0
        ? '还没有扫描结果'
        : `共 ${total} 条 · 可导入 ${okN} 条`;
    }

    async function addManualPath(raw: string): Promise<void> {
      const p = raw.trim();
      if (!p) {
        toast('请输入或选择一个文件 / 文件夹路径', 'error');
        pathInput.focus();
        return;
      }
      const paths = manualPaths.includes(p) ? [...manualPaths] : [...manualPaths, p];
      pathInput.value = '';
      const r = await rescan(paths);
      if (!r.ok) {
        toast(`扫描失败：${r.error ?? '未知错误'}`, 'error', 4500);
        pathInput.value = p;
      }
    }

    async function browseFile(): Promise<void> {
      try {
        const p = await api.chooseImportFile();
        if (p) await addManualPath(p);
      } catch (e) {
        toast(`打开文件选择框失败：${errText(e)}`, 'error');
      }
    }

    async function browseDir(): Promise<void> {
      try {
        const p = await api.chooseImportDir();
        if (p) await addManualPath(p);
      } catch (e) {
        toast(`打开文件夹选择框失败：${errText(e)}`, 'error');
      }
    }

    async function doImport(): Promise<void> {
      if (importing || loading) return;
      const picked = selectedNew();
      if (picked.length === 0) return;
      importing = true;
      setBusy();
      try {
        const result = await api.importSessions(picked);
        if (result.imported > 0) await opts.onImported?.();
        if (result.errors && result.errors.length > 0) {
          toast(`已导入 ${result.imported} 个会话，${result.errors.length} 个失败：${result.errors[0]}`, 'error', 6000);
          importing = false;
          setBusy();
          const r = await rescan([...manualPaths]);
          if (!r.ok) toast(`刷新扫描结果失败：${r.error ?? ''}`, 'error');
          return;
        }
        let msg = `已导入 ${result.imported} 个会话到「未分组」`;
        if (result.skipped > 0) msg += `，跳过 ${result.skipped} 个重复会话`;
        toast(msg, 'ok', 4200);
        handle.close();
      } catch (e) {
        toast(`导入失败：${errText(e)}`, 'error', 5000);
      } finally {
        importing = false;
        if (!closed) setBusy();
      }
    }

    handle = openModal({
      title: '导入会话',
      body,
      footer: [cancelBtn, importBtn],
      width: 780,
      bodyClass: 'import-modal-body',
      onClose: () => {
        closed = true;
        resolve();
      },
    });

    renderStatus({ candidates: [], scanned: [], warnings: [] });
    importBtn.disabled = true;
    void rescan([]);
  });
}
