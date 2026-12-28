import { useEffect, useRef, useState } from 'react';
import { Markdown } from '@/components/Markdown';
import { useConfirm } from '@/components/ui/confirm';
import { showToast } from '@/components/ui/toast';
import { getChatPrompt, getChatPromptDefault, setChatPrompt } from '@/lib/api';

const AUTOSAVE_MS = 800;

function approxTokens(s: string): number {
  return Math.round((s || '').length / 2);
}

export function PromptTab() {
  const { confirm } = useConfirm();
  const [draft, setDraft] = useState('');
  const [defaultPrompt, setDefaultPrompt] = useState('');
  const [loaded, setLoaded] = useState(false);
  const [saving, setSaving] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  // 默认渲染 Markdown 预览，点“编辑”进入 textarea
  const [editing, setEditing] = useState(false);
  const lastSavedRef = useRef('');
  const initialRef = useRef('');

  useEffect(() => {
    let cancelled = false;
    setLoaded(false);
    setLoadError(null);
    getChatPrompt()
      .then((val) => {
        if (cancelled) return;
        setDraft(val);
        lastSavedRef.current = val;
        initialRef.current = val;
      })
      .catch((err: any) => {
        if (cancelled) return;
        setLoadError(err?.mesg || '加载失败');
      })
      .finally(() => {
        if (!cancelled) setLoaded(true);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  // 加载默认提示词，用于判断是否与默认版本不同
  useEffect(() => {
    let cancelled = false;
    getChatPromptDefault()
      .then((val) => {
        if (!cancelled) setDefaultPrompt(val);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, []);

  // 自动保存：内容变化后延迟写入
  useEffect(() => {
    if (!loaded) return;
    if (draft === lastSavedRef.current) return;
    const handle = setTimeout(() => {
      let cancelled = false;
      setSaving(true);
      setChatPrompt(draft)
        .then((val) => {
          if (cancelled) return;
          lastSavedRef.current = val;
        })
        .catch((err: any) => {
          if (cancelled) return;
          showToast(err?.mesg || '保存失败', 'error');
        })
        .finally(() => {
          if (!cancelled) setSaving(false);
        });
      return () => {
        cancelled = true;
      };
    }, AUTOSAVE_MS);
    return () => clearTimeout(handle);
  }, [draft, loaded]);

  // 重置：确认后恢复出厂默认提示词（自动保存会落库）。
  const handleReset = () => {
    void (async () => {
      const ok = await confirm({
        title: '重置系统提示词',
        message: '是否要恢复出厂默认提示词？当前修改将被覆盖。',
      });
      if (!ok) return;
      try {
        const def = await getChatPromptDefault();
        setDraft(def);
        setDefaultPrompt(def);
        initialRef.current = def;
      } catch (err: any) {
        showToast(err?.mesg || '读取默认提示词失败', 'error');
      }
    })();
  };

  if (!loaded) {
    return (
      <div className="h-full flex items-center justify-center text-sm text-neutral-500">
        加载中…
      </div>
    );
  }

  if (loadError) {
    return (
      <div className="h-full flex items-center justify-center text-sm text-red-500">
        {loadError}
      </div>
    );
  }

  const tokens = approxTokens(draft);
  const isModified = defaultPrompt !== '' && draft !== defaultPrompt;

  return (
    <div className="h-full flex flex-col">
      <section className="rounded-lg shadow border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 flex-1 flex flex-col overflow-hidden">
        <div className="px-4 py-3 border-b border-neutral-200 dark:border-neutral-800 flex flex-wrap items-center gap-3">
          {editing ? (
            <button
              type="button"
              onClick={() => setEditing(false)}
              className="border-none rounded-md text-xs px-2.5 py-1 cursor-pointer bg-[#3d6b52] text-white hover:bg-[#325a44]"
            >
              完成
            </button>
          ) : (
            <button
              type="button"
              onClick={() => setEditing(true)}
              className="border border-neutral-200 dark:border-neutral-700 bg-white dark:bg-neutral-800 rounded-md text-xs px-2.5 py-1 cursor-pointer text-neutral-600 dark:text-neutral-300 hover:bg-neutral-100 dark:hover:bg-neutral-700"
            >
              编辑
            </button>
          )}
          {isModified && !editing && (
            <button
              type="button"
              onClick={handleReset}
              className="flex items-center gap-1.5 text-sm text-amber-600 dark:text-amber-500 hover:text-amber-700 dark:hover:text-amber-400"
            >
              <svg
                className="w-4 h-4 flex-none"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="2"
                strokeLinecap="round"
                strokeLinejoin="round"
              >
                <path d="M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z" />
                <line x1="12" y1="9" x2="12" y2="13" />
                <line x1="12" y1="17" x2="12.01" y2="17" />
              </svg>
              <span>已修改，点击此处恢复为默认版本</span>
            </button>
          )}
          <div className="ml-auto flex items-center gap-3">
            <span className="text-sm text-neutral-500 dark:text-neutral-400 font-mono whitespace-nowrap">
              {draft.length} 字符 · ~{tokens} 词元
              {saving && <span className="ml-2 text-neutral-400">· 保存中…</span>}
            </span>
          </div>
        </div>

        <div className="flex-1 overflow-y-auto">
          {editing ? (
            <textarea
              autoComplete="off"
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              spellCheck={false}
              placeholder="聊天底座提示词…"
              className="w-full min-h-full p-4 text-sm font-mono leading-relaxed bg-transparent resize-none focus:outline-none placeholder:text-neutral-400"
            />
          ) : (
            <div className="p-4">
              {draft.trim() ? (
                <Markdown content={draft} />
              ) : (
                <div className="text-sm text-neutral-400">暂无提示词</div>
              )}
            </div>
          )}
        </div>

        <div className="px-4 py-2 border-t border-neutral-200 dark:border-neutral-800 text-xs text-neutral-500 text-right">
          已自动保存
        </div>
      </section>
    </div>
  );
}
