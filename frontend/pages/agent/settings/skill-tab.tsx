// skill/pref 管理界面
// 数据来自 serve 后端 API（skills / prefs 两组接口），不做技能市场。
// 本文件只是列表容器：工具栏 + 列表；
// 详情面板已拆为 pref-panel.tsx / skill-panel.tsx，两者完全独立。
import { useEffect, useMemo, useRef, useState } from 'react';
import {
  ChevronDownIcon,
  ExportIcon,
  HeartIcon,
  ImportIcon,
  MagicIcon,
  SearchIcon,
  ThreeDotsIcon,
  TrashIcon,
} from '@/components/icons';
import { CONTROL_H, CONTROL_ICON } from '@/components/ui/control';
import { Input } from '@/components/ui/input';
import { showToast } from '@/components/ui/toast';
import { useClickOutside } from '@/hooks/use-click-outside';
import {
  deletePref,
  deleteSkill,
  exportPrefs,
  exportSkills,
  getPref,
  getSkill,
  getUser,
  listPrefs,
  listSkills,
  type PrefEntry,
  type SkillEntry,
} from '@/lib/api';
import { ImportModal } from './import-modal';
import type { CreatedItem, PanelItem } from './panel-common';
import { ConfirmModal } from './panel-common';
import { PrefPanel } from './pref-panel';
import { SkillPanel } from './skill-panel';

type TypeFilter = 'pref' | 'skill';

// 列表视图条目：skill 的 body 与 pref 的 body 都落到 body；files 仅 skill 有。
interface ViewItem {
  type: TypeFilter;
  name: string;
  description: string;
  body: string;
  files?: string[];
  usage: number;
  rank: number;
  updated?: number;
  scope?: string; // 项目分区路径；空=全局
  source?: string; // pref 来源标注：private/shared/overridden
}

const keyOf = (e: ViewItem) => `${e.scope ?? ''}/${e.name}`;

export function SkillTab() {
  const [items, setItems] = useState<ViewItem[]>([]);
  const [selectedName, setSelectedName] = useState<string | null>(null);
  // 当前面板展示的条目详情；null 表示新建
  const [selected, setSelected] = useState<PanelItem | null>(null);
  // chip 是互斥 Tab：任意时刻只展示一类，新建/搜索文案跟随当前 Tab
  const [activeType, setActiveType] = useState<TypeFilter>('pref');
  // 用户手动切过 Tab 后不再按条目分布自动改 Tab
  const typeTouched = useRef(false);
  const [query, setQuery] = useState('');
  const [actionsOpen, setActionsOpen] = useState(false);
  const [newMenuOpen, setNewMenuOpen] = useState(false);
  // 桌面选中状态条与移动端底栏：导出（主操作）+ 下拉（删除）分裂按钮
  const [exportMenuOpen, setExportMenuOpen] = useState(false);
  // 导入弹窗（假数据三段式流程）
  const [importOpen, setImportOpen] = useState(false);
  // 批量删除确认弹窗
  const [batchDeleteOpen, setBatchDeleteOpen] = useState(false);
  const [batchDeleting, setBatchDeleting] = useState(false);
  // 打开弹窗时锁定选中项，避免弹窗期间勾选状态变化导致漏删/误删
  const [batchDeleteTargets, setBatchDeleteTargets] = useState<ViewItem[]>([]);
  const [batchDeleteError, setBatchDeleteError] = useState('');
  // 移动端搜索框默认收进溢出菜单，点开后在工具栏下方展开一行
  const [mobileSearchOpen, setMobileSearchOpen] = useState(false);
  const [loading, setLoading] = useState(false);
  // 导出多选：key 与列表行 key 保持一致；未选中任何项时不产生界面变化
  const [checked, setChecked] = useState<Set<string>>(new Set());
  // Shift 区间选的锚点（filtered 内下标）
  const lastIndexRef = useRef<number | null>(null);
  const actionsBtnRef = useRef<HTMLDivElement>(null);
  const newBtnRef = useRef<HTMLDivElement>(null);
  const uidRef = useRef(0);
  // 当前用户是否 admin：skill 的新建/修改/删除仅管理员可操作（后端 requireAdmin）。
  // 读取人人可做，故该标记只用于提示，不用于隐藏任何内容。
  const adminRef = useRef(false);
  // 面板开关与过渡：panelShown 延迟一帧置位，触发 translate-x 过渡动画
  const [panelOpen, setPanelOpen] = useState(false);
  const [panelShown, setPanelShown] = useState(false);

  useEffect(() => {
    if (panelOpen) {
      requestAnimationFrame(() => setPanelShown(true));
    } else {
      setPanelShown(false);
    }
  }, [panelOpen]);

  useClickOutside(actionsBtnRef, () => setActionsOpen(false), actionsOpen);
  useClickOutside(newBtnRef, () => setNewMenuOpen(false), newMenuOpen);
  const exportMenuRef = useRef<HTMLDivElement>(null);
  useClickOutside(exportMenuRef, () => setExportMenuOpen(false), exportMenuOpen);

  const fetchItems = async (type: TypeFilter): Promise<ViewItem[]> => {
    if (type === 'skill') {
      const skills = await listSkills();
      return skills.map((s: SkillEntry) => ({
        type: 'skill' as TypeFilter,
        name: s.name,
        description: s.description,
        body: '',
        files: s.files,
        usage: s.usage,
        rank: s.rank,
        updated: s.updated,
        scope: s.scope,
      }));
    }
    const list = await listPrefs(uidRef.current);
    return list.map((p: PrefEntry) => ({
      type: 'pref' as TypeFilter,
      name: p.name,
      description: p.title,
      body: '',
      usage: p.usage,
      rank: p.rank,
      updated: p.updated,
      source: p.source,
    }));
  };

  const fetchDetail = async (
    type: TypeFilter,
    name: string,
    scope?: string,
  ): Promise<PanelItem> => {
    if (type === 'skill') {
      const s = await getSkill(name, scope);
      return {
        type: 'skill',
        name: s.name,
        description: s.description,
        body: s.body ?? '',
        files: s.files,
        usage: s.usage,
        rank: s.rank,
        updated: s.updated,
        scope,
      };
    }
    const p = await getPref(name, uidRef.current);
    return {
      type: 'pref',
      name: p.name,
      description: p.title,
      body: p.body ?? '',
      usage: p.usage,
      rank: p.rank,
      updated: p.updated,
      source: p.source,
    };
  };

  // 全量加载 pref + skill，类型标记在条目上，过滤在前端完成（保证计数徽章始终准确）
  const loadAll = async (): Promise<ViewItem[]> => {
    setLoading(true);
    try {
      const [prefs, skills] = await Promise.all([fetchItems('pref'), fetchItems('skill')]);
      const list = [
        ...prefs.map((e) => ({ ...e, type: 'pref' as TypeFilter })),
        ...skills.map((e) => ({ ...e, type: 'skill' as TypeFilter })),
      ];
      setItems(list);
      return list;
    } catch (e: any) {
      showToast(e.mesg || '加载失败', 'error');
      return [];
    } finally {
      setLoading(false);
    }
  };

  // 初始加载：拿当前登录 uid → 加载列表，并决定默认 Tab
  useEffect(() => {
    (async () => {
      try {
        const res = await getUser();
        uidRef.current = Number(res.data.user.id);
        adminRef.current = res.data.user.admin === '1';
      } catch (e: any) {
        showToast(e.mesg || '获取用户信息失败', 'error');
      }
      const list = await loadAll();
      // 默认 Tab：未手动切换过时落到有条目的类型，偏好优先
      if (!typeTouched.current) {
        const hasPref = list.some((e) => e.type === 'pref');
        const hasSkill = list.some((e) => e.type === 'skill');
        setActiveType(hasPref ? 'pref' : hasSkill ? 'skill' : 'pref');
      }
      // 进入页面不自动选中任何条目，由用户点击列表打开详情
    })();
  }, []);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return items
      .filter((e) => e.type === activeType)
      .filter(
        (e) => !q || e.name.toLowerCase().includes(q) || e.description.toLowerCase().includes(q),
      )
      .sort((a, b) => a.name.localeCompare(b.name));
  }, [items, query, activeType]);

  // 工具栏文案跟随当前 Tab，避免各处重复三元判断
  const typeLabel = activeType === 'pref' ? '偏好' : '技能';

  // 工具栏分母用当前 Tab 的全部条目数，不受搜索词影响
  const tabTotal = items.filter((e) => e.type === activeType).length;
  const allFilteredChecked = filtered.length > 0 && filtered.every((e) => checked.has(keyOf(e)));

  const toggleOne = (e: ViewItem, index: number, shiftKey: boolean) => {
    const key = keyOf(e);
    setChecked((prev) => {
      const next = new Set(prev);
      if (shiftKey && lastIndexRef.current != null) {
        const from = Math.min(lastIndexRef.current, index);
        const to = Math.max(lastIndexRef.current, index);
        for (const item of filtered.slice(from, to + 1)) next.add(keyOf(item));
      } else if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });
    lastIndexRef.current = index;
  };

  const selectAllFiltered = () => {
    setChecked((prev) => {
      const next = new Set(prev);
      for (const e of filtered) next.add(keyOf(e));
      return next;
    });
  };

  const clearChecked = () => {
    setChecked(new Set());
  };

  // 导出当前 Tab 勾选的条目：keyOf 含 scope 前缀，需拆回 name+scope。
  // 后端为整体失败语义，任一条目失败即报错；成功时浏览器下载即反馈，不额外 toast。
  const onExport = async () => {
    const picked = items
      .filter((e) => e.type === activeType && checked.has(keyOf(e)))
      .map((e) => ({ name: e.name, scope: e.scope }));
    if (picked.length === 0) {
      showToast('请先勾选要导出的条目');
      return;
    }
    try {
      if (activeType === 'pref') {
        await exportPrefs(
          uidRef.current,
          picked.map((p) => p.name),
        );
      } else {
        await exportSkills(picked);
      }
    } catch (e) {
      showToast(e instanceof Error ? e.message : '导出失败', 'error');
    }
  };

  // 打开批量删除弹窗：点击时即锁定目标，后续删除不再依赖可能变化的 checked 状态
  const openBatchDelete = () => {
    const picked = items.filter((e) => e.type === activeType && checked.has(keyOf(e)));
    if (picked.length === 0) {
      showToast('请先勾选要删除的条目');
      return;
    }
    setBatchDeleteTargets(picked);
    setBatchDeleteError('');
    setBatchDeleteOpen(true);
  };

  // 批量删除当前 Tab 勾选的条目：逐条调用既有删除接口，任一失败即中断并报错。
  // 成功后清空选择并刷新列表；被删条目若正开着详情面板，一并关闭。
  const onDeleteSelected = async () => {
    const picked = batchDeleteTargets;
    if (picked.length === 0) {
      setBatchDeleteError('没有选中要删除的条目');
      return;
    }
    setBatchDeleting(true);
    setBatchDeleteError('');
    let ok = 0;
    try {
      for (const e of picked) {
        if (e.type === 'skill') {
          await deleteSkill(e.name, e.scope);
        } else {
          await deletePref(e.name, uidRef.current);
        }
        ok += 1;
      }
      showToast(`已删除 ${ok} 项`);
      setBatchDeleteOpen(false);
      setBatchDeleteTargets([]);
      clearChecked();
      if (selected && picked.some((e) => e.name === selected.name && e.scope === selected.scope)) {
        setSelectedName(null);
        setSelected(null);
        setPanelOpen(false);
      }
      await loadAll();
    } catch (e: any) {
      const msg = e.mesg || `删除失败（已删 ${ok}/${picked.length}）`;
      // 错误同时显示在弹窗内：toast 层级低于弹窗，仅 toast 会被遮住，表现为“毫无反应”
      setBatchDeleteError(msg);
      showToast(msg, 'error');
    } finally {
      setBatchDeleting(false);
    }
  };

  // 列表加载/刷新后剔除已不存在的 key；集合内容未变时不触发 setState
  useEffect(() => {
    const valid = new Set(items.map(keyOf));
    setChecked((prev) => {
      const next = new Set([...prev].filter((k) => valid.has(k)));
      if (next.size === prev.size && [...next].every((k) => prev.has(k))) return prev;
      return next;
    });
  }, [items]);

  const toggleType = (t: TypeFilter) => {
    typeTouched.current = true;
    setActiveType(t);
    // 切 Tab 清空选择与区间锚点，避免跨类型残留
    clearChecked();
    lastIndexRef.current = null;
    // 切走当前条目的类型时关闭详情面板，避免面板与列表类型不一致
    if (selected && selected.type !== t) {
      setSelectedName(null);
      setSelected(null);
      setPanelOpen(false);
    }
  };

  const closePanel = () => {
    // 面板开着时挂起的刷新请求，统一在关闭时执行：避免保存后立刻重渲染列表+面板，
    // 造成点击面板外关闭时的卡顿（新建保存后回传的名称也一并延迟到此刻再落地）
    const pending = pendingRefresh.current;
    pendingRefresh.current = null;
    setSelectedName(pending?.createdName ?? null);
    setSelected(null);
    setPanelOpen(false);
    if (pending) void doRefresh();
  };

  // 打开详情：先用列表缓存占位，再拉详情覆盖（附件增删后 files 要更新）
  const select = async (type: TypeFilter, name: string, scope?: string) => {
    setSelectedName(name);
    setPanelOpen(true);
    const base = items.find((i) => i.name === name && i.scope === scope);
    setSelected(
      base
        ? { ...base, type, body: base.body ?? '' }
        : { type, name, description: '', body: '', usage: 0, rank: 0, scope },
    );
    try {
      const detail = await fetchDetail(type, name, scope);
      setSelected(detail);
    } catch (e: any) {
      showToast(e.mesg || '加载详情失败', 'error');
    }
  };

  // 新建：item=null，由面板自持空草稿
  const startNew = () => {
    setSelectedName(null);
    setSelected(null);
    setPanelOpen(true);
  };

  // 面板内保存/删除后的刷新：面板开着时只挂起（面板自己已同步基线，无需立刻重渲染），
  // 待面板关闭（closePanel）后再统一 loadAll 刷新列表
  const pendingRefresh = useRef<{ createdName?: string } | null>(null);

  const doRefresh = async () => {
    await loadAll();
  };

  const onChanged = (created?: CreatedItem) => {
    // 新建保存成功立刻切到已存在态：面板 key 变化重挂载，dirty 归零，
    // 点面板外可直接关闭；列表刷新仍延迟到关闭时执行
    if (created) {
      setSelectedName(created.name);
      setSelected({
        type: created.type,
        name: created.name,
        description: created.description,
        body: created.body,
        files: created.files,
        usage: 0,
        rank: 0,
        scope: created.scope,
      });
    }
    if (panelOpen) {
      pendingRefresh.current = { createdName: created?.name };
      return;
    }
    void doRefresh();
  };

  // 面板 key 带类型/分区/名称，切条目时整体重挂载，避免残留状态串到下一个条目
  const panelKey = selectedName
    ? `${selected?.type ?? activeType}:${selected?.scope ?? ''}:${selectedName}`
    : `new:${activeType}`;

  return (
    <div className="h-full flex flex-col gap-3 min-h-0">
      {/* 工具栏：类型过滤 chips + 搜索 + 操作，单行（移动端换行） */}
      <div className="flex flex-wrap items-center gap-3 flex-shrink-0">
        <div className="flex items-stretch">
          {(
            [
              ['pref', '偏好'],
              ['skill', '技能'],
            ] as [TypeFilter, string][]
          ).map(([v, label], idx) => {
            const on = activeType === v;
            const count = items.filter((e) => e.type === v).length;
            return (
              <button
                key={v}
                type="button"
                onClick={() => toggleType(v)}
                aria-pressed={on}
                className={`inline-flex items-center gap-1.5 ${CONTROL_H} px-3 text-base transition-colors border ${
                  idx === 0 ? 'rounded-l-md' : 'rounded-r-md -ml-px'
                } ${
                  on
                    ? v === 'skill'
                      ? 'bg-green-50 border-green-200 text-green-700 hover:border-green-300 dark:bg-green-900/30 dark:border-green-800/50 dark:text-green-400'
                      : 'bg-red-50 border-red-200 text-red-600 hover:border-red-300 dark:bg-red-900/30 dark:border-red-800/50 dark:text-red-400'
                    : 'bg-white border-neutral-200 text-neutral-500 hover:bg-neutral-50 dark:bg-transparent dark:border-neutral-700 dark:text-neutral-400'
                }`}
              >
                {v === 'skill' ? <MagicIcon size={16} /> : <HeartIcon size={16} />}
                <span className="max-md:hidden">{label}</span>
                <span
                  className={`rounded-full px-1.5 text-sm ${
                    on
                      ? v === 'skill'
                        ? 'bg-white/70 text-green-700 dark:bg-green-950/40 dark:text-green-400'
                        : 'bg-white/70 text-red-600 dark:bg-red-950/40 dark:text-red-400'
                      : 'bg-neutral-100 text-neutral-400 dark:bg-neutral-800 dark:text-neutral-500'
                  }`}
                >
                  {count}
                </span>
              </button>
            );
          })}
        </div>
        <div className="h-6 w-px bg-neutral-200 dark:bg-neutral-700 max-md:hidden" />
        <div className="relative w-full max-w-xs flex-1 min-w-[160px] max-md:hidden">
          <Input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={`搜索${typeLabel}…`}
            className={`${CONTROL_H} text-base w-full pr-8`}
          />
          <SearchIcon
            size={16}
            className="absolute right-2.5 top-1/2 -translate-y-1/2 text-neutral-400 pointer-events-none"
          />
        </div>
        {/* 操作区：桌面平铺按钮；移动端收进溢出菜单，保证工具栏单行 */}
        <div className="ml-auto hidden md:flex items-center gap-2">
          {/* 选中状态条：贴在「新建」按钮左侧，不再独占一行 */}
          {checked.size > 0 && (
            <div className="flex items-center gap-3 text-sm whitespace-nowrap">
              <span>
                已选 <b className="text-red-600 dark:text-red-400">{checked.size}</b> / {tabTotal}{' '}
                项
              </span>
              <button
                type="button"
                onClick={selectAllFiltered}
                className="text-red-600 dark:text-red-400 hover:underline"
              >
                全选
              </button>
              <button
                type="button"
                onClick={clearChecked}
                className="text-red-600 dark:text-red-400 hover:underline"
              >
                清除
              </button>
              {/* 导出（主操作）+ 下拉（删除）：与右侧「新建+导入」同款分裂按钮 */}
              <div ref={exportMenuRef} className="relative flex">
                <button
                  type="button"
                  onClick={onExport}
                  className={`inline-flex items-center justify-center gap-2 ${CONTROL_H} pl-4 pr-3 rounded-l-md text-base font-medium border border-neutral-200 bg-white transition-colors hover:bg-neutral-100 dark:border-neutral-800 dark:bg-neutral-950 dark:hover:bg-neutral-800 ${
                    activeType === 'pref'
                      ? 'text-red-600 hover:text-red-600 dark:text-red-400 dark:hover:text-red-400'
                      : 'text-green-700 hover:text-green-700 dark:text-green-400 dark:hover:text-green-400'
                  }`}
                >
                  <ExportIcon size={16} />
                  导出
                </button>
                <button
                  type="button"
                  aria-label="更多操作"
                  onClick={() => setExportMenuOpen(!exportMenuOpen)}
                  className={`inline-flex items-center justify-center ${CONTROL_H} w-7 rounded-r-md border border-l-0 border-neutral-200 bg-white transition-colors hover:bg-neutral-100 dark:border-neutral-800 dark:bg-neutral-950 dark:hover:bg-neutral-800 ${
                    activeType === 'pref'
                      ? 'text-red-600 dark:text-red-400'
                      : 'text-green-700 dark:text-green-400'
                  }`}
                >
                  <ChevronDownIcon size={14} />
                </button>
                {exportMenuOpen && (
                  <div
                    className="absolute top-full right-0 mt-1 z-50 w-32 rounded-md border border-neutral-200 dark:border-neutral-700 bg-white dark:bg-neutral-900 shadow-lg p-1"
                    onMouseDown={(e) => e.stopPropagation()}
                  >
                    <button
                      type="button"
                      onClick={() => {
                        setExportMenuOpen(false);
                        openBatchDelete();
                      }}
                      className="w-full flex items-center gap-2 px-2 py-1.5 text-base rounded hover:bg-neutral-100 dark:hover:bg-neutral-800 text-red-600 dark:text-red-400"
                    >
                      <TrashIcon size={14} />
                      删除
                    </button>
                  </div>
                )}
              </div>
            </div>
          )}
          {/* 新建（主操作）+ 下拉（导入）：合并为一个分裂按钮，节省工具栏空间 */}
          <div ref={newBtnRef} className="relative flex">
            <button
              type="button"
              onClick={startNew}
              className={`inline-flex items-center justify-center gap-2 ${CONTROL_H} pl-4 pr-3 rounded-l-md text-base font-medium border border-neutral-200 bg-white transition-colors hover:bg-neutral-100 dark:border-neutral-800 dark:bg-neutral-950 dark:hover:bg-neutral-800 ${
                activeType === 'pref'
                  ? 'text-red-600 hover:text-red-600 dark:text-red-400 dark:hover:text-red-400'
                  : 'text-green-700 hover:text-green-700 dark:text-green-400 dark:hover:text-green-400'
              }`}
            >
              {activeType === 'pref' ? <HeartIcon size={16} /> : <MagicIcon size={16} />}
              新建
            </button>
            <button
              type="button"
              aria-label="更多操作"
              onClick={() => setNewMenuOpen(!newMenuOpen)}
              className={`inline-flex items-center justify-center ${CONTROL_H} w-7 rounded-r-md border border-l-0 border-neutral-200 bg-white transition-colors hover:bg-neutral-100 dark:border-neutral-800 dark:bg-neutral-950 dark:hover:bg-neutral-800 ${
                activeType === 'pref'
                  ? 'text-red-600 dark:text-red-400'
                  : 'text-green-700 dark:text-green-400'
              }`}
            >
              <ChevronDownIcon size={14} />
            </button>
            {newMenuOpen && (
              <div className="absolute top-full right-0 mt-1 z-50 w-32 rounded-md border border-neutral-200 dark:border-neutral-700 bg-white dark:bg-neutral-900 shadow-lg p-1">
                <button
                  type="button"
                  onClick={() => {
                    setNewMenuOpen(false);
                    setImportOpen(true);
                  }}
                  className="w-full flex items-center gap-2 px-2 py-1.5 text-base rounded hover:bg-neutral-100 dark:hover:bg-neutral-800"
                >
                  <ImportIcon size={14} />
                  导入
                </button>
              </div>
            )}
          </div>
        </div>
        <div ref={actionsBtnRef} className="ml-auto md:hidden relative">
          <button
            type="button"
            onClick={() => setActionsOpen(!actionsOpen)}
            aria-label="更多操作"
            className={`inline-flex items-center justify-center ${CONTROL_ICON} rounded-md border border-neutral-200 bg-white hover:bg-neutral-100 dark:border-neutral-800 dark:bg-neutral-950 dark:hover:bg-neutral-800`}
          >
            <ThreeDotsIcon size={16} />
          </button>
          {actionsOpen && (
            <div className="absolute top-full right-0 mt-1 z-50 w-40 rounded-md border border-neutral-200 dark:border-neutral-700 bg-white dark:bg-neutral-900 shadow-lg p-1">
              <button
                type="button"
                onClick={() => {
                  setActionsOpen(false);
                  startNew();
                }}
                className={`w-full flex items-center gap-2 px-2 py-1.5 text-base rounded hover:bg-neutral-100 dark:hover:bg-neutral-800 ${
                  activeType === 'pref'
                    ? 'text-red-600 dark:text-red-400'
                    : 'text-green-700 dark:text-green-400'
                }`}
              >
                {activeType === 'pref' ? <HeartIcon size={14} /> : <MagicIcon size={14} />}
                新建
              </button>
              <button
                type="button"
                onClick={() => {
                  setActionsOpen(false);
                  setImportOpen(true);
                }}
                className="w-full flex items-center gap-2 px-2 py-1.5 text-base rounded hover:bg-neutral-100 dark:hover:bg-neutral-800"
              >
                <ImportIcon size={14} />
                导入
              </button>
              <button
                type="button"
                onClick={() => {
                  setActionsOpen(false);
                  setMobileSearchOpen(true);
                }}
                className="w-full flex items-center gap-2 px-2 py-1.5 text-base rounded hover:bg-neutral-100 dark:hover:bg-neutral-800"
              >
                <SearchIcon size={14} />
                搜索
              </button>
            </div>
          )}
        </div>
      </div>

      {/* 移动端搜索行：从溢出菜单展开，独立于工具栏避免挢乱布局 */}
      {mobileSearchOpen && (
        <div className="md:hidden relative flex-shrink-0">
          <Input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={`搜索${typeLabel}…`}
            className={`${CONTROL_H} text-base w-full pr-8`}
            autoFocus
          />
          <button
            type="button"
            onClick={() => setMobileSearchOpen(false)}
            aria-label="收起搜索"
            className="absolute right-2 top-1/2 -translate-y-1/2 text-neutral-400 hover:text-neutral-600 dark:hover:text-neutral-300"
          >
            <SearchIcon size={16} />
          </button>
        </div>
      )}

      <div className="flex-1 min-h-0 flex min-w-0 gap-4">
        {/* 列表区：密集表格（移动端降级为堆叠卡片，隐藏 rank/使用/更新列） */}
        <div className="flex-1 min-w-0 rounded-lg shadow border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 flex flex-col min-h-0 overflow-hidden">
          <div className="flex-1 overflow-y-auto min-h-0">
            {loading && <div className="p-6 text-base text-neutral-400 text-center">加载中…</div>}
            {!loading && filtered.length === 0 && (
              <div className="p-6 text-base text-neutral-400 text-center">没有匹配的条目</div>
            )}
            {filtered.length > 0 && (
              <table className="w-full border-collapse">
                <thead className="max-md:hidden">
                  <tr className="text-left text-sm text-neutral-500 dark:text-neutral-400 bg-neutral-50 dark:bg-neutral-800/50 border-b border-neutral-200 dark:border-neutral-800">
                    <th className="w-10 px-4 py-2.5">
                      <input
                        type="checkbox"
                        checked={allFilteredChecked}
                        onChange={(ev) =>
                          ev.target.checked ? selectAllFiltered() : clearChecked()
                        }
                        aria-label="全选"
                        className="h-4 w-4 accent-red-600 cursor-pointer align-middle"
                      />
                    </th>
                    <th className="px-4 py-2.5 font-medium">名称</th>
                    <th className="px-4 py-2.5 font-medium max-md:hidden">描述</th>
                  </tr>
                </thead>
                <tbody>
                  {filtered.map((e, index) => (
                    <tr
                      key={`${e.scope ?? ''}/${e.name}`}
                      onClick={() => select(e.type, e.name, e.scope)}
                      className={`cursor-pointer border-b border-neutral-100 dark:border-neutral-800/60 transition-colors max-md:block ${
                        checked.has(keyOf(e))
                          ? 'bg-orange-50 dark:bg-orange-950/30'
                          : selectedName === e.name
                            ? 'bg-neutral-100 dark:bg-neutral-800'
                            : 'hover:bg-neutral-50 dark:hover:bg-neutral-800/50'
                      }`}
                    >
                      <td className="px-4 py-3 max-md:py-2.5 w-10 align-top">
                        <input
                          type="checkbox"
                          checked={checked.has(keyOf(e))}
                          onClick={(ev) => ev.stopPropagation()}
                          onChange={(ev) =>
                            toggleOne(e, index, (ev.nativeEvent as MouseEvent).shiftKey)
                          }
                          aria-label={`选择 ${e.name}`}
                          className="h-4 w-4 max-md:h-[22px] max-md:w-[22px] accent-red-600 cursor-pointer"
                        />
                      </td>
                      <td className="px-4 py-3 max-md:py-2.5 font-medium min-w-0">
                        <div className="flex items-center gap-1.5 min-w-0">
                          {e.type === 'skill' ? (
                            <MagicIcon size={14} className="text-green-600 flex-shrink-0" />
                          ) : (
                            <HeartIcon size={14} className="text-red-500 flex-shrink-0" />
                          )}
                          <span className="block truncate">{e.name}</span>
                          {e.type === 'pref' && e.source === 'shared' && (
                            <span className="flex-shrink-0 px-1.5 py-0.5 rounded text-sm border border-amber-500/60 text-amber-600 dark:text-amber-400">
                              共享
                            </span>
                          )}
                          {e.type === 'pref' && e.source === 'overridden' && (
                            <span className="flex-shrink-0 px-1.5 py-0.5 rounded text-sm border border-blue-500/60 text-blue-600 dark:text-blue-400">
                              修改版
                            </span>
                          )}
                          {e.scope && (
                            <span
                              title={e.scope}
                              className={`flex-shrink-0 px-1.5 py-0.5 rounded text-sm border ${
                                e.type === 'skill'
                                  ? 'border-green-500/60 text-green-600 dark:text-green-400'
                                  : 'border-red-500/60 text-red-500 dark:text-red-400'
                              }`}
                            >
                              {e.scope.split('/').filter(Boolean).pop()}
                            </span>
                          )}
                        </div>
                      </td>
                      <td className="px-4 py-3 text-sm text-neutral-500 dark:text-neutral-400 max-md:block max-md:py-1 max-md:pb-2.5">
                        {e.description}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
          {checked.size > 0 && (
            <div className="md:hidden sticky bottom-0 z-10 flex items-center gap-3 px-4 py-3 bg-neutral-800 text-white dark:bg-neutral-950 flex-shrink-0">
              <span className="text-sm">
                {checked.size}/{tabTotal}
              </span>
              <span className="flex-1" />
              <button
                type="button"
                aria-label="全选"
                title="全选"
                onClick={selectAllFiltered}
                className={`${CONTROL_ICON} inline-flex items-center justify-center rounded-md border border-neutral-500 text-neutral-200`}
              >
                <svg
                  xmlns="http://www.w3.org/2000/svg"
                  width="16"
                  height="16"
                  fill="currentColor"
                  viewBox="0 0 16 16"
                  aria-hidden="true"
                >
                  <path d="M3 14.5A1.5 1.5 0 0 1 1.5 13V3A1.5 1.5 0 0 1 3 1.5h8a.5.5 0 0 1 0 1H3a.5.5 0 0 0-.5.5v10a.5.5 0 0 0 .5.5h10a.5.5 0 0 0 .5-.5V8a.5.5 0 0 1 1 0v5a1.5 1.5 0 0 1-1.5 1.5z" />
                  <path d="m8.354 10.354 7-7a.5.5 0 0 0-.708-.708L8 9.293 5.354 6.646a.5.5 0 1 0-.708.708l3 3a.5.5 0 0 0 .708 0" />
                </svg>
              </button>
              <button
                type="button"
                aria-label="清除"
                title="清除"
                onClick={clearChecked}
                className={`${CONTROL_ICON} inline-flex items-center justify-center rounded-md border border-neutral-500 text-neutral-200`}
              >
                <svg
                  xmlns="http://www.w3.org/2000/svg"
                  width="16"
                  height="16"
                  fill="currentColor"
                  viewBox="0 0 16 16"
                  aria-hidden="true"
                >
                  <path
                    fillRule="evenodd"
                    d="M4 2a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2zm2-1a1 1 0 0 0-1 1v8a1 1 0 0 0 1 1h8a1 1 0 0 0 1-1V2a1 1 0 0 0-1-1zM2 5a1 1 0 0 0-1 1v8a1 1 0 0 0 1 1h8a1 1 0 0 0 1-1v-1h1v1a2 2 0 0 1-2 2H2a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h1v1z"
                  />
                </svg>
              </button>
              {/* 导出（主操作）+ 下拉（删除）：分裂按钮，与「新建+导入」同款风格 */}
              <div ref={exportMenuRef} className="relative flex">
                <button
                  type="button"
                  aria-label="导出"
                  title="导出"
                  onClick={onExport}
                  className={`${CONTROL_H} pl-3 pr-2 inline-flex items-center justify-center rounded-l-md border border-neutral-500 text-neutral-200`}
                >
                  <ExportIcon size={18} />
                </button>
                <button
                  type="button"
                  aria-label="更多操作"
                  onClick={() => setExportMenuOpen(!exportMenuOpen)}
                  className={`${CONTROL_H} w-7 inline-flex items-center justify-center rounded-r-md border border-l-0 border-neutral-500 text-neutral-200`}
                >
                  <ChevronDownIcon size={14} />
                </button>
                {exportMenuOpen && (
                  <div
                    className="absolute bottom-full right-0 mb-1 z-50 w-32 rounded-md border border-neutral-200 dark:border-neutral-700 bg-white dark:bg-neutral-900 shadow-lg p-1"
                    onMouseDown={(e) => e.stopPropagation()}
                  >
                    <button
                      type="button"
                      onClick={() => {
                        setExportMenuOpen(false);
                        openBatchDelete();
                      }}
                      className="w-full flex items-center gap-2 px-2 py-1.5 text-base rounded text-red-600 dark:text-red-400 hover:bg-neutral-100 dark:hover:bg-neutral-800"
                    >
                      <TrashIcon size={16} /> 删除 ({checked.size})
                    </button>
                  </div>
                )}
              </div>
            </div>
          )}
        </div>
      </div>

      {/* 详情面板：偏好与技能各自独立组件，互不影响 */}
      {/* 新建时 selected 为 null，面板类型跟随当前 Tab */}
      {panelOpen &&
        ((selected ? selected.type === 'skill' : activeType === 'skill') ? (
          <SkillPanel
            key={panelKey}
            item={selected}
            shown={panelShown}
            isAdmin={adminRef.current}
            scopes={[
              ...new Set(
                items.filter((i) => i.type === 'skill' && i.scope).map((i) => i.scope as string),
              ),
            ]}
            onClose={closePanel}
            onChanged={onChanged}
          />
        ) : (
          <PrefPanel
            key={panelKey}
            item={selected}
            uid={uidRef.current}
            shown={panelShown}
            onClose={closePanel}
            onChanged={onChanged}
          />
        ))}
      {importOpen && (
        <ImportModal
          open
          onClose={() => setImportOpen(false)}
          onImported={() => void doRefresh()}
        />
      )}
      {batchDeleteOpen && (
        <ConfirmModal
          title={`删除 ${batchDeleteTargets.length} 项${typeLabel}`}
          confirmText="删除"
          destructive
          disabled={batchDeleting}
          onConfirm={onDeleteSelected}
          onClose={() => !batchDeleting && setBatchDeleteOpen(false)}
        >
          {batchDeleteError && (
            <div className="mb-3 rounded-md border border-red-300 bg-red-50 px-3 py-2 text-sm text-red-700 dark:border-red-800 dark:bg-red-950/40 dark:text-red-300">
              {batchDeleteError}
            </div>
          )}
          <div className="text-base text-neutral-600 dark:text-neutral-300">
            将删除 {batchDeleteTargets.length} 项{typeLabel}，删除后不可恢复，确定？
          </div>
        </ConfirmModal>
      )}
    </div>
  );
}
