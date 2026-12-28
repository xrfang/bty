import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { ModelOption } from './types';
import { pickCurrentModel, pickRestoreModel, resolveDefaultModel } from './use-chat-stream';

// 模型选择器的解析规则回归测试。
// 背景：localStorage 与历史消息里的模型写法是"历史遗留"的——vendor 可能存 vendor id
// （VolcAP）而非列表展示名（火山引擎），模型名可能缺版本后缀。匹配一旦要求严格全等，
// 仍可用的模型会被判成已下线并静默回退列表第一个，表现为"选了 glm，回合结束后变回 deepseek"。

const mk = (
  vendor: string,
  vendor_id: string,
  name: string,
  extra: Partial<ModelOption> = {},
): ModelOption => ({
  vendor,
  vendor_id,
  name,
  charge_by: 'token',
  image: '',
  thinking: '',
  context_size: '',
  owner: 'global',
  ...extra,
});

// 与线上一致的形态：列表首项是 deepseek（回退时会落到它），用户选中的是火山引擎的 glm。
const DEEPSEEK = mk('DeepSeek', 'DeepSeek', 'deepseek-v4.1-flash');
const GLM = mk('火山引擎', 'VolcAP', 'glm-5-3-flash-260828');
const ACTIVE = [DEEPSEEK, GLM];

describe('pickCurrentModel：保持用户选择，不误判下线', () => {
  it('历史消息写法（vendor 存 id + 模型名缺版本后缀）仍能命中用户选的模型', () => {
    // 用户复现场景：发送一条消息后，历史最后一条 assistant 的 model/vendor 就是这种写法
    const hit = pickCurrentModel({ vendor: 'VolcAP', name: 'glm-5-3-flash' }, ACTIVE);
    expect(hit).toEqual({ vendor: '火山引擎', name: 'glm-5-3-flash-260828' });
  });

  it('vendor 展示名 + 模型名全等：命中同一项', () => {
    const hit = pickCurrentModel({ vendor: '火山引擎', name: 'glm-5-3-flash-260828' }, ACTIVE);
    expect(hit).toEqual({ vendor: '火山引擎', name: 'glm-5-3-flash-260828' });
  });

  it('vendor id + 模型名全等：命中同一项（vendor 归一化起效）', () => {
    const hit = pickCurrentModel({ vendor: 'VolcAP', name: 'glm-5-3-flash-260828' }, ACTIVE);
    expect(hit).toEqual({ vendor: '火山引擎', name: 'glm-5-3-flash-260828' });
  });

  it('反向前缀：saved 名比列表名更长时也能命中', () => {
    const list = [DEEPSEEK, mk('火山引擎', 'VolcAP', 'glm-5-3-flash')];
    const hit = pickCurrentModel({ vendor: 'VolcAP', name: 'glm-5-3-flash-260828' }, list);
    expect(hit).toEqual({ vendor: '火山引擎', name: 'glm-5-3-flash' });
  });

  it('vendor 大小写/空白差异不影响同 vendor 匹配', () => {
    const hit = pickCurrentModel({ vendor: '  volcap ', name: 'glm-5-3-flash-260828' }, ACTIVE);
    expect(hit).toEqual({ vendor: '火山引擎', name: 'glm-5-3-flash-260828' });
  });

  it('跨 vendor 但模型名全等（同名模型换供应商）：命中该模型而非列表第一个', () => {
    const list = [DEEPSEEK, mk('别的供应商', 'Other', 'glm-5-3-flash-260828')];
    const hit = pickCurrentModel({ vendor: 'VolcAP', name: 'glm-5-3-flash-260828' }, list);
    expect(hit).toEqual({ vendor: '别的供应商', name: 'glm-5-3-flash-260828' });
  });

  it('同 vendor 前缀有多个候选时取最长（最接近完整版本号）', () => {
    const list = [
      DEEPSEEK,
      mk('火山引擎', 'VolcAP', 'glm-5-3-flash-v1'),
      mk('火山引擎', 'VolcAP', 'glm-5-3-flash-260828'),
    ];
    const hit = pickCurrentModel({ vendor: 'VolcAP', name: 'glm-5-3-flash' }, list);
    expect(hit).toEqual({ vendor: '火山引擎', name: 'glm-5-3-flash-260828' });
  });

  it('前缀必须有分隔符边界：glm-5 不误配 glm-50', () => {
    const list = [
      DEEPSEEK,
      mk('火山引擎', 'VolcAP', 'glm-50'),
      mk('火山引擎', 'VolcAP', 'glm-50-pro'),
    ];
    const hit = pickCurrentModel({ vendor: 'VolcAP', name: 'glm-5' }, list);
    expect(hit).toEqual({ vendor: 'DeepSeek', name: 'deepseek-v4.1-flash' });
  });

  it('模型确实已下线（列表里没有）：才回退列表第一个', () => {
    const list = [DEEPSEEK, mk('火山引擎', 'VolcAP', 'glm-5-3-flash-260828')];
    const hit = pickCurrentModel({ vendor: 'VolcAP', name: 'qwen-max' }, list);
    expect(hit).toEqual({ vendor: 'DeepSeek', name: 'deepseek-v4.1-flash' });
  });

  it('无历史记录：取列表第一个；列表为空：返回 null', () => {
    expect(pickCurrentModel(null, ACTIVE)).toEqual({
      vendor: 'DeepSeek',
      name: 'deepseek-v4.1-flash',
    });
    expect(pickCurrentModel({ vendor: 'VolcAP', name: 'glm-5-3-flash' }, [])).toBeNull();
  });
});

describe('resolveDefaultModel：命中后把遗留写法规范化回写', () => {
  const store = new Map<string, string>();

  beforeEach(() => {
    store.clear();
    vi.stubGlobal('localStorage', {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => {
        store.set(k, v);
      },
      removeItem: (k: string) => {
        store.delete(k);
      },
      clear: () => store.clear(),
      key: (i: number) => [...store.keys()][i] ?? null,
      get length() {
        return store.size;
      },
    });
  });

  it('localStorage 是遗留写法时：返回列表规范值并回写，不改变"选过哪个模型"', () => {
    store.set('chat.lastModel', JSON.stringify({ vendor: 'VolcAP', name: 'glm-5-3-flash' }));
    const hit = resolveDefaultModel(ACTIVE);
    expect(hit).toEqual({ vendor: '火山引擎', name: 'glm-5-3-flash-260828' });
    expect(JSON.parse(store.get('chat.lastModel') ?? '{}')).toEqual({
      vendor: '火山引擎',
      name: 'glm-5-3-flash-260828',
    });
  });

  it('localStorage 为空：回退列表第一个', () => {
    expect(resolveDefaultModel(ACTIVE)).toEqual({
      vendor: 'DeepSeek',
      name: 'deepseek-v4.1-flash',
    });
  });
});

describe('pickRestoreModel：会话切换恢复模型的优先级链', () => {
  const msg = (role: 'user' | 'assistant', vendor?: string, model?: string) => ({
    id: `${role}-${vendor}-${model}`,
    sessionId: 's1',
    role,
    content: '',
    time: '',
    vendor,
    model,
  });

  it('savedModel 优先于历史 assistant 与 localStorage 默认', () => {
    const msgs = [msg('user'), msg('assistant', 'DeepSeek', 'deepseek-v4.1-flash')];
    expect(
      pickRestoreModel({ vendor: '火山引擎', name: 'glm-5-3-flash-260828' }, msgs, DEEPSEEK),
    ).toEqual({
      vendor: '火山引擎',
      name: 'glm-5-3-flash-260828',
    });
  });

  it('savedModel 未提供（后端未记录）时回退历史最后一条带 model/vendor 的 assistant', () => {
    const msgs = [
      msg('user'),
      msg('assistant', 'DeepSeek', 'deepseek-v4.1-flash'),
      msg('user'),
      msg('assistant', '火山引擎', 'glm-5-3-flash-260828'),
    ];
    expect(pickRestoreModel(null, msgs, DEEPSEEK)).toEqual({
      vendor: '火山引擎',
      name: 'glm-5-3-flash-260828',
    });
  });

  it('savedModel 与历史 assistant 均无时回退全局默认（localStorage）', () => {
    expect(pickRestoreModel(null, [msg('user')], DEEPSEEK)).toEqual(DEEPSEEK);
    expect(pickRestoreModel(undefined, [], DEEPSEEK)).toEqual(DEEPSEEK);
  });

  it('历史 assistant 缺 model 或 vendor 时不作为回退来源', () => {
    const msgs = [msg('assistant', 'DeepSeek'), msg('assistant', undefined, 'glm-5')];
    expect(pickRestoreModel(null, msgs, DEEPSEEK)).toEqual(DEEPSEEK);
  });
});
