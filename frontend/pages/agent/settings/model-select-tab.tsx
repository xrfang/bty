import { useQuery } from '@tanstack/react-query';
import { useRef, useState } from 'react';
import { showToast } from '@/components/ui/toast';
import { useClickOutside } from '@/hooks/use-click-outside';
import type { Model, User, Vendor } from '@/lib/api';
import { getUser, listModels, listVendors, updateUser } from '@/lib/api';

const CARD =
  'rounded-xl border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 p-4 sm:p-5';

interface Group {
  id: string;
  name: string;
  models: { id: number; name: string }[];
}

// 按 vendor 分组模型列表（保持接口返回顺序）
function groupModels(models: Model[], vendors: Vendor[]): Group[] {
  const nameOf = new Map(vendors.map((v) => [v.id, v.name]));
  const groups: Group[] = [];
  for (const m of models) {
    let g = groups.find((x) => x.id === m.vendor_id);
    if (!g) {
      g = {
        id: m.vendor_id,
        name: nameOf.get(m.vendor_id) || `供应商 #${m.vendor_id}`,
        models: [],
      };
      groups.push(g);
    }
    g.models.push({ id: Number(m.id), name: m.name });
  }
  return groups;
}

// 解析 users.models JSON（如 "[1,3]"）；空串或非法 = 不限制（空数组）
function parseModels(s: string): number[] {
  if (!s) return [];
  try {
    const arr = JSON.parse(s);
    return Array.isArray(arr) ? arr.map(Number).filter((n) => Number.isFinite(n)) : [];
  } catch {
    return [];
  }
}

// 头像：取名字/登录名首字
function Avatar({ user }: { user: User }) {
  return (
    <span className="w-8 h-8 rounded-full bg-blue-100 dark:bg-blue-950 text-blue-600 dark:text-blue-400 flex items-center justify-center text-sm font-semibold flex-shrink-0">
      {(user.name || user.login).charAt(0)}
    </span>
  );
}

// 模型 chip：用户多选
function ModelChip({
  on,
  onClick,
  children,
}: {
  on: boolean;
  onClick: () => void;
  children: React.ReactNode;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={`inline-flex items-center gap-1.5 rounded-full border px-3.5 py-1 text-sm transition-colors ${
        on
          ? 'border-blue-500 bg-blue-50 text-blue-700 dark:bg-blue-950/40 dark:text-blue-300 font-medium'
          : 'border-neutral-200 dark:border-neutral-700 text-neutral-500 hover:border-blue-400'
      }`}
    >
      <span className={`text-xs ${on ? 'opacity-100' : 'opacity-0'}`}>✓</span>
      {children}
    </button>
  );
}

export function ModelSelectTab() {
  // 供应商/模型/用户列表一次拉齐，入 query 缓存
  const dataQuery = useQuery({
    queryKey: ['model-select-data'],
    queryFn: async () => {
      const [vendors, models, userRes] = await Promise.all([
        listVendors(),
        listModels({ all: true }),
        getUser(),
      ]);
      const list = userRes.data.users ?? [userRes.data.user];
      const s: Record<string, string> = {};
      for (const u of list) s[u.id] = (u.models ?? '').trim();
      return {
        users: list,
        groups: groupModels(models, vendors),
        sel: s,
        currentUid: userRes.data.user.id,
      };
    },
    staleTime: 0,
  });
  const loading = dataQuery.isPending;
  const loadErr = dataQuery.error
    ? (dataQuery.error as { mesg?: string }).mesg || '加载配置失败'
    : '';
  const users = dataQuery.data?.users ?? [];
  const groups = dataQuery.data?.groups ?? [];

  // sel: uid -> users.models 原始字符串；空串或 "all"=不限制，JSON 数组（含 "[]"）=限制模式
  const [sel, setSel] = useState<Record<string, string>>({});
  const [activeUid, setActiveUid] = useState('');
  const currentUid = dataQuery.data?.currentUid ?? '';
  const [menuOpen, setMenuOpen] = useState(false);
  const dropdownRef = useRef<HTMLDivElement>(null);
  useClickOutside(dropdownRef, () => setMenuOpen(false), menuOpen);

  // 数据首次落地时初始化 sel 与默认选中用户
  const initializedRef = useRef(false);
  if (dataQuery.data && !initializedRef.current) {
    initializedRef.current = true;
    setSel(dataQuery.data.sel);
    setActiveUid(dataQuery.data.users[0]?.id ?? '');
  }

  const active = users.find((u) => u.id === activeUid);
  // 不限制判定：users.models 为空串或 "all"（hap 会丢弃空串参数，故用 all 哨兵）
  const isFree = (uid: string) => {
    const raw = (sel[uid] ?? '').trim();
    return raw === '' || raw === 'all';
  };
  const activeModels = active && !isFree(active.id) ? parseModels(sel[active.id] ?? '') : [];
  const free = active ? isFree(active.id) : false;
  const countLabel = (uid: string) =>
    isFree(uid) ? '不限制' : `${parseModels(sel[uid] ?? '').length} 个`;
  // tab 计数徽标：不限制显示"不限制"，否则只显示数字
  const cntBadge = (uid: string) =>
    isFree(uid) ? '不限制' : String(parseModels(sel[uid] ?? '').length);
  const toggleModel = (mid: number) => {
    if (!active) return;
    const cur = parseModels(sel[active.id] ?? '');
    const next = cur.includes(mid) ? cur.filter((x) => x !== mid) : [...cur, mid];
    const raw = JSON.stringify(next);
    setSel((prev) => ({ ...prev, [active.id]: raw }));
    persist(active.id, raw);
  };

  // 不限制开关：开启=存 "all"（不限制）；关闭=存 "[]"（限制模式，由用户逐个勾选）
  const setFree = () => {
    if (!active) return;
    const next = free ? '[]' : 'all';
    setSel((prev) => ({ ...prev, [active.id]: next }));
    persist(active.id, next);
  };
  // 立即保存单个用户的模型限制（原始字符串：空串=不限制）
  const persist = async (uid: string, models: string) => {
    try {
      await updateUser(uid, { models });
    } catch (err: any) {
      showToast(err?.mesg || '保存失败', 'error');
    }
  };

  if (loading) return <div className={`max-w-3xl ${CARD} text-sm text-neutral-500`}>加载中…</div>;
  if (loadErr) return <div className={`max-w-3xl ${CARD} text-sm text-red-600`}>{loadErr}</div>;

  return (
    <div className="max-w-3xl">
      <div className="mb-5">
        <p className="text-sm text-neutral-600 dark:text-neutral-400">
          管理<b>用户权限</b>：每个用户可用哪些模型。
        </p>
      </div>

      {active && (
        <div className={CARD}>
          {/* 桌面：顶部 tab */}
          <div className="hidden md:flex gap-1 border-b border-neutral-200 dark:border-neutral-800 mb-4 overflow-x-auto">
            {users.map((u) => (
              <button
                key={u.id}
                type="button"
                onClick={() => setActiveUid(u.id)}
                className={`flex items-center gap-2 whitespace-nowrap px-3.5 pt-2 pb-2.5 text-sm border-b-2 -mb-px transition-colors ${
                  u.id === activeUid
                    ? 'border-blue-500 text-blue-600 dark:text-blue-400 font-medium'
                    : 'border-transparent text-neutral-500 hover:text-neutral-800 dark:hover:text-neutral-200'
                }`}
              >
                <span>{u.name || u.login}</span>
                <span
                  className={`inline-flex items-center justify-center min-w-[17px] h-[17px] px-1.5 rounded-full text-[10px] font-semibold leading-none ${
                    u.id === activeUid
                      ? 'bg-blue-50 text-blue-600 dark:bg-blue-950 dark:text-blue-400'
                      : 'bg-neutral-100 text-neutral-500 dark:bg-neutral-800'
                  }`}
                >
                  {cntBadge(u.id)}
                </span>
              </button>
            ))}
          </div>

          {/* 手机：下拉选择 */}
          <div className="md:hidden relative mb-4" ref={dropdownRef}>
            <button
              type="button"
              onClick={() => setMenuOpen((v) => !v)}
              className="flex w-full items-center gap-3 rounded-lg border border-neutral-200 dark:border-neutral-800 px-3 py-2.5 text-left"
            >
              <Avatar user={active} />
              <span className="flex-1 min-w-0">
                <span className="block text-sm font-medium truncate">
                  {active.name || active.login}
                </span>
                <span className="block text-xs text-neutral-500">
                  {active.login} · {countLabel(active.id)}
                </span>
              </span>
              <span
                className={`text-neutral-400 transition-transform ${menuOpen ? 'rotate-180' : ''}`}
              >
                ▾
              </span>
            </button>
            {menuOpen && (
              <div className="absolute left-0 right-0 top-full mt-1 z-40 rounded-lg border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 shadow-xl p-1 max-h-[60vh] overflow-y-auto">
                {users.map((u) => (
                  <button
                    key={u.id}
                    type="button"
                    onClick={() => {
                      setActiveUid(u.id);
                      setMenuOpen(false);
                    }}
                    className={`flex w-full items-center gap-3 rounded-md px-2.5 py-2 text-left ${
                      u.id === activeUid
                        ? 'bg-blue-50 dark:bg-blue-950/40'
                        : 'hover:bg-neutral-50 dark:hover:bg-neutral-800'
                    }`}
                  >
                    <Avatar user={u} />
                    <span className="min-w-0">
                      <span className="flex items-center gap-1.5 text-sm">
                        {u.name || u.login}
                        {u.admin === '1' && (
                          <span className="px-1.5 py-0.5 text-xs rounded bg-blue-100 dark:bg-blue-950 text-blue-700 dark:text-blue-300">
                            管理员
                          </span>
                        )}
                        {u.login} · {countLabel(u.id)}
                      </span>
                    </span>
                  </button>
                ))}
              </div>
            )}
          </div>

          {/* 详情：选中用户 */}
          <div className="flex items-center gap-2 mb-3 text-xs text-neutral-500">
            <span>{active.login}</span>
            {active.admin === '1' && (
              <span className="px-1.5 py-0.5 rounded bg-blue-100 dark:bg-blue-950 text-blue-700 dark:text-blue-300">
                管理员
              </span>
            )}
            {active.id === currentUid && (
              <span className="px-1.5 py-0.5 rounded bg-green-100 dark:bg-green-950 text-green-700 dark:text-green-300">
                当前用户
              </span>
            )}
          </div>

          <div className="flex items-center justify-between gap-3 rounded-lg border border-neutral-200 dark:border-neutral-800 bg-neutral-50 dark:bg-neutral-900/50 px-4 py-3 mb-4">
            <div className="text-sm">
              <div className="font-semibold">不限制使用模型</div>
              <div className="text-xs text-neutral-500">
                开启后该用户可使用全部启用模型；关闭后仅能使用下方勾选的模型。
              </div>
            </div>
            <label className="relative inline-flex flex-shrink-0 cursor-pointer">
              <input
                type="checkbox"
                className="sr-only peer"
                checked={free}
                onChange={() => setFree()}
              />
              <span className="w-11 h-6 rounded-full bg-neutral-300 dark:bg-neutral-700 peer-checked:bg-blue-500 transition-colors" />
              <span className="absolute left-0.5 top-0.5 w-5 h-5 rounded-full bg-white shadow transition-transform peer-checked:translate-x-5" />
            </label>
          </div>

          <div className={free ? 'opacity-40 pointer-events-none' : ''}>
            {groups.map((g) => (
              <div key={g.id} className="mt-3 first:mt-1">
                <div className="text-xs text-neutral-500 mb-2">
                  <b className="text-neutral-800 dark:text-neutral-200 font-medium">{g.name}</b> ·{' '}
                  {g.models.length} 个模型
                </div>
                <div className="flex flex-wrap gap-2">
                  {g.models.map((m) => (
                    <ModelChip
                      key={m.id}
                      on={activeModels.includes(m.id)}
                      onClick={() => toggleModel(m.id)}
                    >
                      {m.name}
                    </ModelChip>
                  ))}
                </div>
              </div>
            ))}
          </div>

          <div className="mt-4 text-xs text-neutral-500">
            当前：
            <b className="text-neutral-800 dark:text-neutral-200">
              {free ? '不限制' : `${activeModels.length} 个模型`}
            </b>
          </div>
        </div>
      )}
    </div>
  );
}
